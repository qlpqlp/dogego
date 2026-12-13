// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dogego/applog"
	"dogego/consensus"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

const (
	// One confirmed inputs-unavailable at tip+1 is enough: false positives are rare.
	utxoInputsUnavailableRepairMinStreak = 1
	utxoInputsUnavailableRepairCooldown  = 2 * time.Second
	// File-order chunk for the one-pass funding scan. Random per-height reads
	// made the same repair look like a multi-day chain rebuild.
	utxoFundingScanChunk = 1024
)

var (
	utxoInputsRepairMu       sync.Mutex
	utxoInputsRepairHeight   int64 = -1
	utxoInputsRepairStreak   int
	utxoInputsRepairLastAt   time.Time
	utxoInputsRepairInFlight bool
	utxoLastConnectFailMu    sync.Mutex
	utxoLastConnectFailH     int64 = -1
	utxoLastConnectFailErr   string
	// fundingScanFloor is the lowest height already walked by this process.
	// Heights >= floor have been searched. The scan continues downward and
	// never restarts at the tip. The same height is stored on disk so a
	// restart resumes instead of rereading the chain.
	fundingScanFloor int64 = -1
)

// connectErrNeedsUtxoReplay reports ConnectBlock failures where the UTXO tip claims to
// be ready but required prevouts/heights are missing (typical after a force-killed flush).
func connectErrNeedsUtxoReplay(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "inputs unavailable") ||
		strings.Contains(s, "missing funding height")
}

func noteUtxoInputsUnavailable(height int64) int {
	utxoInputsRepairMu.Lock()
	defer utxoInputsRepairMu.Unlock()
	if height != utxoInputsRepairHeight {
		utxoInputsRepairHeight = height
		utxoInputsRepairStreak = 1
		return 1
	}
	utxoInputsRepairStreak++
	return utxoInputsRepairStreak
}

func clearUtxoInputsUnavailableStreak() {
	utxoInputsRepairMu.Lock()
	utxoInputsRepairHeight = -1
	utxoInputsRepairStreak = 0
	utxoInputsRepairMu.Unlock()
}

// lowestMissingFundingCreateHeight finds the earliest create height of prevouts in
// connectHeight's block that are missing from chainstate, via txindex + journal.
// Returns -1 when none can be resolved (no txindex hit).
func lowestMissingFundingCreateHeight(bs *BlockStoreCtx, connectHeight int64) int64 {
	if bs == nil || bs.Utxo == nil || bs.Journal == nil || bs.Raw == nil || bs.TxIndex == nil || connectHeight < 0 {
		return -1
	}
	h80, err := bs.Journal.ReadHeaderAt(connectHeight)
	if err != nil {
		return -1
	}
	raw, err := bs.Raw.Get(pow.BlockHashLE(h80))
	if err != nil || len(raw) < 80 {
		return -1
	}
	lowest := int64(-1)
	_ = wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
		if tx == nil || consensus.IsCoinbaseTx(tx) {
			return nil
		}
		for i := range tx.Vin {
			in := &tx.Vin[i]
			if consensus.IsNullOutpoint(in) {
				continue
			}
			if _, ok := bs.Utxo.UnspentHeight(in.PrevHash, in.PrevIdx); ok {
				continue
			}
			unspent, uerr := bs.Utxo.OutpointUnspent(in.PrevHash, in.PrevIdx)
			if uerr == nil && unspent {
				continue
			}
			txid := pow.LEUint256DisplayHex(in.PrevHash[:])
			blockHash, _, lerr := bs.TxIndex.Lookup(txid)
			if lerr != nil {
				continue
			}
			ch, herr := bs.Journal.HeightByBlockHashLE(blockHash)
			if herr != nil || ch < 0 {
				continue
			}
			if lowest < 0 || ch < lowest {
				lowest = ch
			}
		}
		return nil
	})
	return lowest
}

type missingPrev struct {
	hash [32]byte
	vout uint32
}

func collectMissingConnectPrevouts(bs *BlockStoreCtx, connectHeight int64) []missingPrev {
	return collectMissingPrevoutsInRange(bs, connectHeight, 1, 0)
}

const (
	// utxoFundingLookaheadBlocks: before a full body read, also collect coins
	// missing for the next stored blocks. Damaged chainstates miss a coin every
	// few dozen blocks; one read per block was ~6 minutes per handful of blocks.
	utxoFundingLookaheadBlocks = 2048
	// utxoFundingLookaheadMaxInputs bounds the chainstate lookups the lookahead costs.
	utxoFundingLookaheadMaxInputs = 400_000
)

// collectMissingPrevoutsInRange lists prevouts spent by blocks [from, from+count)
// that chainstate lacks, excluding outputs created inside the range itself.
// In a valid chain every such prevout is unspent at from-1, so restoring it
// early is exactly what the per-block repair would do later. maxInputs > 0
// stops reading further blocks once that many inputs were checked.
func collectMissingPrevoutsInRange(bs *BlockStoreCtx, from int64, count int, maxInputs int) []missingPrev {
	if bs == nil || bs.Utxo == nil || bs.Journal == nil || bs.Raw == nil || from < 0 || count <= 0 {
		return nil
	}
	var bodies [][]byte
	for h := from; h < from+int64(count); h++ {
		h80, err := bs.Journal.ReadHeaderAt(h)
		if err != nil {
			break
		}
		raw, err := bs.Raw.Get(pow.BlockHashLE(h80))
		if err != nil || len(raw) < 80 {
			break
		}
		bodies = append(bodies, raw)
	}
	// A parent created earlier in the range is never in chainstate before
	// connect and never in a body below it. Searching for it made every scan
	// end in "not found through genesis".
	created := make(map[[32]byte]struct{})
	for _, raw := range bodies {
		_ = wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
			if tx != nil {
				created[tx.TxHash()] = struct{}{}
			}
			return nil
		})
	}
	seen := make(map[missingPrev]struct{})
	var miss []missingPrev
	checked := 0
	for bi, raw := range bodies {
		if bi > 0 && maxInputs > 0 && checked >= maxInputs {
			break
		}
		_ = wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
			if tx == nil || consensus.IsCoinbaseTx(tx) {
				return nil
			}
			for i := range tx.Vin {
				in := &tx.Vin[i]
				if consensus.IsNullOutpoint(in) {
					continue
				}
				if _, same := created[in.PrevHash]; same {
					continue
				}
				m := missingPrev{hash: in.PrevHash, vout: in.PrevIdx}
				if _, dup := seen[m]; dup {
					continue
				}
				seen[m] = struct{}{}
				checked++
				if unspent, uerr := bs.Utxo.OutpointUnspent(in.PrevHash, in.PrevIdx); uerr == nil && unspent {
					continue
				}
				miss = append(miss, m)
			}
			return nil
		})
	}
	return miss
}

// widenScanWithLookahead adds coins missing for the blocks after connectHeight
// (excluding ones already wanted) so one full body read restores them all.
func widenScanWithLookahead(bs *BlockStoreCtx, connectHeight int64, need []missingPrev) []missingPrev {
	ahead := collectMissingPrevoutsInRange(bs, connectHeight, utxoFundingLookaheadBlocks, utxoFundingLookaheadMaxInputs)
	if len(ahead) == 0 {
		return need
	}
	have := make(map[missingPrev]struct{}, len(need))
	for _, m := range need {
		have[m] = struct{}{}
	}
	out := need
	for _, m := range ahead {
		if _, ok := have[m]; !ok {
			out = append(out, m)
		}
	}
	return out
}

func restoreMissingPrevFromTx(bs *BlockStoreCtx, m missingPrev, fundTx *wire.Tx, createH int64) bool {
	if bs == nil || bs.Utxo == nil || fundTx == nil || int(m.vout) >= len(fundTx.Vout) || createH < 0 {
		return false
	}
	o := fundTx.Vout[m.vout]
	bs.Utxo.RestoreMissingOutpoint(m.hash, m.vout, store.UtxoEntry{
		Value:    o.Value,
		PkScript: append([]byte(nil), o.PkScript...),
		Height:   createH,
		Coinbase: consensus.IsCoinbaseTx(fundTx),
	})
	return true
}

// maybeRepairUtxoInjectMissingFunding restores wiped prevouts from txindex+raw (or a
// bounded body scan) into chainstate without a multi-day soft rewind.
func maybeRepairUtxoInjectMissingFunding(bs *BlockStoreCtx, connectHeight int64) int {
	miss := collectMissingConnectPrevouts(bs, connectHeight)
	if len(miss) == 0 {
		return 0
	}
	n := 0
	var needScan []missingPrev
	type indexedFund struct {
		m     missingPrev
		tx    *wire.Tx
		block [32]byte
	}
	var indexed []indexedFund
	for _, m := range miss {
		if bs.TxIndex == nil {
			needScan = append(needScan, m)
			continue
		}
		txid := pow.LEUint256DisplayHex(m.hash[:])
		fundTx, lerr := store.LoadIndexedTx(bs.TxIndex, bs.Raw, txid)
		if lerr != nil || fundTx == nil {
			needScan = append(needScan, m)
			continue
		}
		blockHash, _, lerr := bs.TxIndex.Lookup(txid)
		if lerr != nil {
			needScan = append(needScan, m)
			continue
		}
		if ch, herr := bs.Journal.HeightByBlockHashLE(blockHash); herr == nil && ch >= 0 {
			if restoreMissingPrevFromTx(bs, m, fundTx, ch) {
				n++
				continue
			}
		}
		// The tx is indexed. Only its block height is outside the recent
		// header cache. A body scan is the wrong tool for that.
		indexed = append(indexed, indexedFund{m: m, tx: fundTx, block: blockHash})
	}
	if len(indexed) > 0 {
		want := make(map[[32]byte]struct{}, len(indexed))
		for _, it := range indexed {
			want[it.block] = struct{}{}
		}
		store.SetBootStatus(store.BootStatus{
			Stage:      "utxo",
			File:       store.UtxoChainstateDirName,
			Detail:     fmt.Sprintf("Recovering chainstate · resolving %d funding block height(s) from headers", len(want)),
			ItemsDone:  0,
			ItemsTotal: uint64(len(want)),
			Ready:      false,
		})
		heights, herr := bs.Journal.HeightsForHashes(want)
		if herr != nil {
			applog.Line("utxo", fmt.Sprintf("inputs unavailable at height %d: header height lookup: %v", connectHeight, herr))
		}
		for _, it := range indexed {
			ch, ok := heights[it.block]
			if !ok || ch < 0 || !restoreMissingPrevFromTx(bs, it.m, it.tx, ch) {
				needScan = append(needScan, it.m)
				continue
			}
			n++
		}
	}
	if len(needScan) == 0 {
		return n
	}
	tip := connectHeight - 1
	if tip < 0 {
		tip = 0
	}
	wantNeed := make(map[[32]byte][]missingPrev, len(needScan))
	for _, m := range needScan {
		wantNeed[m.hash] = append(wantNeed[m.hash], m)
	}
	chainDir := blockStoreChainDir(bs)
	currentKey := fundingWantKey(wantNeed)
	if fundingScanExhausted(chainDir, tip+1, currentKey) {
		return n
	}
	current := needScan
	needScan = widenScanWithLookahead(bs, connectHeight, needScan)
	widenedKey := fundingWantKeyOf(needScan)
	applog.Line("utxo", fmt.Sprintf("inputs unavailable at height %d: %d funding tx(s) not in the tx index; scanning stored bodies once for %d missing coin(s) in the next %d blocks",
		connectHeight, len(wantNeed), len(needScan), utxoFundingLookaheadBlocks))
	n += restoreMissingByFileOrderScan(bs, needScan, tip)
	if widenedKey != currentKey && fundingScanExhausted(chainDir, tip+1, widenedKey) && anyStillMissing(bs, current) {
		// The widened read reached the end of every blk file; rereading for
		// this block alone would find the same nothing.
		markFundingScanExhausted(chainDir, tip+1, currentKey)
	}
	return n
}

func fundingWantKeyOf(ms []missingPrev) string {
	want := make(map[[32]byte][]missingPrev, len(ms))
	for _, m := range ms {
		want[m.hash] = append(want[m.hash], m)
	}
	return fundingWantKey(want)
}

func anyStillMissing(bs *BlockStoreCtx, ms []missingPrev) bool {
	for _, m := range ms {
		if unspent, err := bs.Utxo.OutpointUnspent(m.hash, m.vout); err != nil || !unspent {
			return true
		}
	}
	return false
}

// fundingScanFloorFile is the resume cursor for the one-pass body scan.
// It sits in the chain data dir, not inside the chainstate DB, and is removed
// when the scan finishes.
func fundingScanFloorFile(chainDir string) string {
	if strings.TrimSpace(chainDir) == "" {
		return ""
	}
	return filepath.Join(chainDir, "funding-scan-floor")
}

func readFundingScanFloor(chainDir string) (int64, bool) {
	p := fundingScanFloorFile(chainDir)
	if p == "" {
		return 0, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func writeFundingScanFloor(chainDir string, height int64) {
	p := fundingScanFloorFile(chainDir)
	if p == "" || height < 0 {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatInt(height, 10)), 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		// Windows refuses to rename over an existing file.
		_ = os.Remove(p)
		if err2 := os.Rename(tmp, p); err2 != nil {
			_ = os.Remove(tmp)
		}
	}
}

func removeFundingScanFloor(chainDir string) {
	p := fundingScanFloorFile(chainDir)
	if p == "" {
		return
	}
	_ = os.Remove(p)
	_ = os.Remove(p + ".tmp")
}

// resolveFundingScanFloor picks the resume height. A disk cursor is used only
// when this process has not already walked lower. Heights above the connect
// tip are ignored so a stale file cannot skip the blocks that still need a look.
func resolveFundingScanFloor(memFloor, tip int64, diskFloor int64, diskOK bool) int64 {
	floor := memFloor
	// 0 is not a resume point. A finished scan used to latch 0, and the next
	// missing transaction was then reported as absent without reading a block.
	if floor <= 0 && diskOK && diskFloor > 0 {
		floor = diskFloor
	}
	if floor <= 0 || floor > tip+1 {
		return tip + 1
	}
	return floor
}

// applyWantedBlock restores missing prevouts created by this block and indexes
// the block only when one of those transactions was in it.
func applyWantedBlock(bs *BlockStoreCtx, raw []byte, blockHash [32]byte, height int64, wanted map[[32]byte][]missingPrev) int {
	if bs == nil || len(raw) < 80 || len(wanted) == 0 {
		return 0
	}
	restored := 0
	before := len(wanted)
	_ = wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
		if tx == nil || len(wanted) == 0 {
			return nil
		}
		ms, ok := wanted[tx.TxHash()]
		if !ok {
			return nil
		}
		for _, m := range ms {
			if restoreMissingPrevFromTx(bs, m, tx, height) {
				restored++
			}
		}
		delete(wanted, tx.TxHash())
		return nil
	})
	if bs.TxIndex != nil && len(wanted) < before {
		_ = bs.TxIndex.IndexBlockAppend(blockHash, raw)
	}
	return restored
}

// restoreMissingSequential reads every blk*.dat record once, in file order, and
// decodes only blocks below floor. File order is not height order: refilled
// holes and re-fetched bodies are appended after much higher blocks, so the
// walk runs to the end of the files instead of stopping at the first record
// at or above floor. The resume cursor is a file position for the same reason.
// done is false when the sequential reader could not start; the caller then
// uses the height-window scan.
func restoreMissingSequential(bs *BlockStoreCtx, wanted map[[32]byte][]missingPrev, floor int64, chainDir string) (int, bool) {
	if bs == nil || bs.Journal == nil || bs.Raw == nil || floor <= 0 || len(wanted) == 0 {
		return 0, false
	}
	wantKey := fundingWantKey(wanted)
	if fundingScanExhausted(chainDir, floor, wantKey) {
		return 0, true
	}
	var seq *store.ContiguousSeq
	var err error
	if fileNum, off, ok := readFundingScanPos(chainDir, floor, wantKey); ok {
		seq, err = bs.Raw.OpenContiguousSeqAtPos(fileNum, off)
	}
	if seq == nil {
		seq, err = bs.Raw.OpenContiguousSeq(0)
	}
	if err != nil || seq == nil {
		return 0, false
	}
	defer seq.Close()
	store.SetBootStatus(store.BootStatus{
		Stage:      "utxo",
		File:       store.UtxoChainstateDirName,
		Detail:     fmt.Sprintf("Recovering chainstate · reading stored blocks below %d (%d TX(s) left)", floor, len(wanted)),
		ItemsDone:  0,
		ItemsTotal: uint64(floor),
		Ready:      false,
	})
	keep := func(hash [32]byte) bool {
		h, ok, herr := bs.Journal.HeightForHash(hash)
		return herr == nil && ok && h >= 0 && h < floor
	}
	restored := 0
	records := 0
	var walkErr error
	for len(wanted) > 0 {
		hash, raw, kept, err := seq.NextSelected(keep)
		if err != nil {
			walkErr = err
			break
		}
		records++
		if kept {
			if chainH, ok, herr := bs.Journal.HeightForHash(hash); herr == nil && ok {
				restored += applyWantedBlock(bs, raw, hash, chainH, wanted)
			}
		}
		if records%8192 == 0 {
			if fileNum, off, ok := seq.Position(); ok {
				writeFundingScanPos(chainDir, fileNum, off, floor, wantKey)
				store.SetBootStatus(store.BootStatus{
					Stage:      "utxo",
					File:       store.UtxoChainstateDirName,
					Detail:     fmt.Sprintf("Recovering chainstate · read %d stored blocks, now in blk%05d.dat (%d TX(s) left)", records, fileNum, len(wanted)),
					ItemsDone:  uint64(records),
					ItemsTotal: uint64(floor),
					Ready:      false,
				})
			}
		}
	}
	if walkErr != nil && !errorsIsEOF(walkErr) && records == 0 {
		return restored, false
	}
	utxoInputsRepairMu.Lock()
	fundingScanFloor = -1
	utxoInputsRepairMu.Unlock()
	removeFundingScanFloor(chainDir)
	removeFundingScanUp(chainDir)
	if len(wanted) > 0 && (walkErr == nil || errorsIsEOF(walkErr)) {
		// Every stored body was read. Rereading them on the next retry finds the
		// same nothing; that loop is what kept recovery busy for days.
		markFundingScanExhausted(chainDir, floor, wantKey)
	}
	return restored, true
}

func fundingScanUpFile(chainDir string) string {
	if strings.TrimSpace(chainDir) == "" {
		return ""
	}
	return filepath.Join(chainDir, "funding-scan-up")
}

func fundingScanDoneFile(chainDir string) string {
	if strings.TrimSpace(chainDir) == "" {
		return ""
	}
	return filepath.Join(chainDir, "funding-scan-done")
}

// readFundingScanPos reads "pos file offset floor key". Older height cursors
// are ignored: they assumed file order matched height order.
func readFundingScanPos(chainDir string, floor int64, wantKey string) (uint32, int64, bool) {
	p := fundingScanUpFile(chainDir)
	if p == "" || floor <= 0 || wantKey == "" {
		return 0, 0, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, 0, false
	}
	fields := strings.Fields(string(b))
	if len(fields) != 5 || fields[0] != "pos" || fields[4] != wantKey {
		return 0, 0, false
	}
	fn, err1 := strconv.ParseUint(fields[1], 10, 32)
	off, err2 := strconv.ParseInt(fields[2], 10, 64)
	f, err3 := strconv.ParseInt(fields[3], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || f != floor || off < 0 {
		return 0, 0, false
	}
	return uint32(fn), off, true
}

func writeFundingScanPos(chainDir string, fileNum uint32, offset, floor int64, wantKey string) {
	p := fundingScanUpFile(chainDir)
	if p == "" || offset < 0 || floor <= 0 || wantKey == "" {
		return
	}
	body := fmt.Sprintf("pos %d %d %d %s", fileNum, offset, floor, wantKey)
	writeFileReplace(p, []byte(body))
}

func fundingScanExhausted(chainDir string, floor int64, wantKey string) bool {
	p := fundingScanDoneFile(chainDir)
	if p == "" || wantKey == "" {
		return false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	fields := strings.Fields(string(b))
	return len(fields) == 2 && fields[0] == strconv.FormatInt(floor, 10) && fields[1] == wantKey
}

func markFundingScanExhausted(chainDir string, floor int64, wantKey string) {
	p := fundingScanDoneFile(chainDir)
	if p == "" || wantKey == "" {
		return
	}
	writeFileReplace(p, []byte(strconv.FormatInt(floor, 10)+" "+wantKey))
}

func writeFileReplace(p string, body []byte) {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		// Windows refuses to rename over an existing file.
		_ = os.Remove(p)
		if err2 := os.Rename(tmp, p); err2 != nil {
			_ = os.Remove(tmp)
		}
	}
}

func fundingWantKey(wanted map[[32]byte][]missingPrev) string {
	if len(wanted) == 0 {
		return ""
	}
	keys := make([]string, 0, len(wanted))
	for h := range wanted {
		keys = append(keys, hex.EncodeToString(h[:]))
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, ",")))
	return hex.EncodeToString(sum[:8])
}

func removeFundingScanUp(chainDir string) {
	p := fundingScanUpFile(chainDir)
	if p == "" {
		return
	}
	_ = os.Remove(p)
	_ = os.Remove(p + ".tmp")
}

func errorsIsEOF(err error) bool {
	return err == io.EOF
}

// restoreMissingByFileOrderScan walks stored bodies downward in blk-file order.
// Each height is searched at most once (fundingScanFloor, also saved on disk).
// Matching blocks are indexed so a crash can restore those coins from the tx
// index. Every other block is only parsed: writing the whole tx index here
// turned a handful of missing transactions into a multi-hour chain rewrite.
func restoreMissingByFileOrderScan(bs *BlockStoreCtx, need []missingPrev, tip int64) int {
	if bs == nil || bs.Journal == nil || bs.Raw == nil || len(need) == 0 || tip < 0 {
		return 0
	}
	wanted := make(map[[32]byte][]missingPrev, len(need))
	for _, m := range need {
		wanted[m.hash] = append(wanted[m.hash], m)
	}
	chainDir := blockStoreChainDir(bs)
	utxoInputsRepairMu.Lock()
	memFloor := fundingScanFloor
	utxoInputsRepairMu.Unlock()
	diskFloor, diskOK := readFundingScanFloor(chainDir)
	floor := resolveFundingScanFloor(memFloor, tip, diskFloor, diskOK)
	if restored, done := restoreMissingSequential(bs, wanted, floor, chainDir); done {
		return restored
	}
	restored := 0
	for len(wanted) > 0 && floor > 0 {
		hi := floor - 1
		lo := hi - utxoFundingScanChunk + 1
		if lo < 0 {
			lo = 0
		}
		n := int(hi - lo + 1)
		hashes := make([][32]byte, n)
		heights := make([]int64, n)
		for i := 0; i < n; i++ {
			h := lo + int64(i)
			heights[i] = h
			h80, err := bs.Journal.ReadHeaderAt(h)
			if err != nil || len(h80) < 80 {
				continue
			}
			hashes[i] = pow.BlockHashLE(h80)
		}
		bodies, err := bs.Raw.GetInFileOrder(hashes)
		if err != nil {
			bodies = nil
		}
		for i := 0; i < n; i++ {
			raw := []byte(nil)
			if i < len(bodies) {
				raw = bodies[i]
			}
			if len(raw) < 80 && hashes[i] != ([32]byte{}) {
				raw, _ = bs.Raw.Get(hashes[i])
			}
			if len(raw) < 80 {
				continue
			}
			if len(wanted) == 0 {
				continue
			}
			h := heights[i]
			before := len(wanted)
			_ = wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
				if tx == nil || len(wanted) == 0 {
					return nil
				}
				ms, ok := wanted[tx.TxHash()]
				if !ok {
					return nil
				}
				for _, m := range ms {
					if restoreMissingPrevFromTx(bs, m, tx, h) {
						restored++
					}
				}
				delete(wanted, tx.TxHash())
				return nil
			})
			if bs.TxIndex != nil && len(wanted) < before {
				_ = bs.TxIndex.IndexBlockAppend(hashes[i], raw)
			}
		}
		floor = lo
		utxoInputsRepairMu.Lock()
		fundingScanFloor = floor
		utxoInputsRepairMu.Unlock()
		writeFundingScanFloor(chainDir, floor)
		store.SetBootStatus(store.BootStatus{
			Stage:      "utxo",
			File:       store.UtxoChainstateDirName,
			Detail:     fmt.Sprintf("Recovering chainstate · scanned to %d (%d TX(s) left)", lo, len(wanted)),
			ItemsDone:  uint64(tip - lo),
			ItemsTotal: uint64(tip + 1),
			Ready:      false,
		})
		if lo == 0 {
			break
		}
	}
	if len(wanted) == 0 || floor == 0 {
		removeFundingScanFloor(chainDir)
	}
	return restored
}

// maybeRepairUtxoOnInputsUnavailable restores coins wiped by an interrupted flush
// without moving chainActive backward. Returns true when the caller should retry
// ConnectBlock.
func maybeRepairUtxoOnInputsUnavailable(bs *BlockStoreCtx, connectHeight int64, err error) bool {
	if !connectErrNeedsUtxoReplay(err) || bs == nil || bs.Utxo == nil || bs.Journal == nil || bs.Raw == nil {
		return false
	}
	streak := noteUtxoInputsUnavailable(connectHeight)
	if streak < utxoInputsUnavailableRepairMinStreak {
		return false
	}
	if tip := bs.Utxo.TipHeight(); tip < 0 || tip >= connectHeight {
		// Already connected: restoring its "missing" inputs would resurrect
		// coins that block spent.
		return false
	}

	utxoInputsRepairMu.Lock()
	if utxoInputsRepairInFlight {
		utxoInputsRepairMu.Unlock()
		return false
	}
	if !utxoInputsRepairLastAt.IsZero() && time.Since(utxoInputsRepairLastAt) < utxoInputsUnavailableRepairCooldown {
		utxoInputsRepairMu.Unlock()
		return false
	}
	utxoInputsRepairInFlight = true
	utxoInputsRepairLastAt = time.Now()
	utxoInputsRepairMu.Unlock()
	defer func() {
		utxoInputsRepairMu.Lock()
		utxoInputsRepairInFlight = false
		utxoInputsRepairMu.Unlock()
		store.SetChainstateRecoverOwnsDisk(false)
	}()

	// Restore wiped coins in place. Do not soft-rewind: moving the tip backward
	// and re-applying blocks deletes coins without undo and cannot recreate
	// ones created below the window. That loop is what stretched recovery
	// from minutes into days.
	store.SetChainstateRecoverOwnsDisk(true)
	if n := maybeRepairUtxoInjectMissingFunding(bs, connectHeight); n > 0 {
		applog.Line("utxo", fmt.Sprintf("inputs unavailable at height %d: restored %d missing funding coin(s); retrying connect",
			connectHeight, n))
		utxoInputsRepairMu.Lock()
		utxoInputsRepairStreak = 0
		utxoInputsRepairMu.Unlock()
		return true
	}
	if noteFundingNotFoundOnce(connectHeight) {
		applog.Line("utxo", fmt.Sprintf("inputs unavailable at height %d: funding coins are not in any stored block body; this chainstate cannot connect past %d and needs a rebuild from a known-good snapshot (stored blocks and headers are fine)", connectHeight, connectHeight-1))
		store.SetBootStatus(store.BootStatus{
			Stage:  "utxo",
			File:   store.UtxoChainstateDirName,
			Detail: fmt.Sprintf("Chainstate is missing coins needed at height %d. Stored blocks are fine; the chainstate needs a rebuild.", connectHeight),
			Ready:  false,
		})
	}
	return false
}

var (
	fundingNotFoundMu sync.Mutex
	fundingNotFoundH  int64 = -1
)

// noteFundingNotFoundOnce is true the first time a height reports no funding
// coins. Retries every couple of seconds otherwise flood the log.
func noteFundingNotFoundOnce(height int64) bool {
	fundingNotFoundMu.Lock()
	defer fundingNotFoundMu.Unlock()
	if fundingNotFoundH == height {
		return false
	}
	fundingNotFoundH = height
	return true
}

func noteConnectFailForUtxoRepair(height int64, err error) {
	if err == nil || height < 0 {
		return
	}
	utxoLastConnectFailMu.Lock()
	utxoLastConnectFailH = height
	utxoLastConnectFailErr = err.Error()
	utxoLastConnectFailMu.Unlock()
}

func lastConnectFailNeedsUtxoReplay(tip int64) (height int64, errMsg string, ok bool) {
	utxoLastConnectFailMu.Lock()
	defer utxoLastConnectFailMu.Unlock()
	if utxoLastConnectFailH != tip+1 {
		return -1, "", false
	}
	if !strings.Contains(utxoLastConnectFailErr, "inputs unavailable") {
		return -1, "", false
	}
	return utxoLastConnectFailH, utxoLastConnectFailErr, true
}

// maybeRepairUtxoOnConnectStall runs inputs-unavailable soft rewind when SyncUtxo reports
// a stall and the last ConnectBlock error at tip+1 was inputs unavailable.
func maybeRepairUtxoOnConnectStall(bs *BlockStoreCtx, err error) {
	if !isConnectStallErr(err) || bs == nil || bs.Utxo == nil {
		return
	}
	tip := bs.Utxo.TipHeight()
	h, msg, ok := lastConnectFailNeedsUtxoReplay(tip)
	if !ok {
		return
	}
	_ = maybeRepairUtxoOnInputsUnavailable(bs, h, fmt.Errorf("%s", msg))
}
