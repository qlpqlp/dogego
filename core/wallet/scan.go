// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	"dogego/chain"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// ScannedTx is a wallet-affecting transaction found by scanning raw blocks.
type ScannedTx struct {
	TxID        string
	Category    string // receive | send
	Address     string
	AmountKoinu int64
	FeeKoinu    int64 // send rows: inputs minus all outputs (persisted for compact tx index)
	Vout        uint32
	BlockHeight int64
}

type walletCoin struct {
	value  int64
	script []byte
	addr   string
	height int64
}

// ScanBlocksRange walks contiguous raw blocks [startHeight, tip] for tracked scriptPubKeys.
// priorReceives seeds the in-memory UTXO map with wallet receive rows below startHeight so
// incremental single-block indexing still records sends.
func ScanBlocksRange(
	j *store.HeaderJournal,
	raw *store.RawBlockStore,
	tracked [][]byte,
	pkhVer, shVer byte,
	startHeight int64,
	txHexByID map[string]string,
	priorReceives []ScannedTx,
) ([]ScannedTx, error) {
	return ScanBlocksRangeTo(j, raw, tracked, pkhVer, shVer, startHeight, -1, txHexByID, priorReceives)
}

// ScanBlocksRangeTo walks [startHeight, endHeight] inclusive. endHeight < 0 means contiguous tip.
func ScanBlocksRangeTo(
	j *store.HeaderJournal,
	raw *store.RawBlockStore,
	tracked [][]byte,
	pkhVer, shVer byte,
	startHeight, endHeight int64,
	txHexByID map[string]string,
	priorReceives []ScannedTx,
) ([]ScannedTx, error) {
	if j == nil || raw == nil {
		return nil, fmt.Errorf("scan: missing chain data")
	}
	if len(tracked) == 0 {
		return nil, nil
	}
	if startHeight < 0 {
		startHeight = 0
	}
	// When the caller already bounded endHeight (chunked catch-up), trust that range.
	// ContiguousRawBodyHeight walks genesis→tip via raw.Has and disagrees with bundled
	// checkpoint tips on large chains (returns -1 / hangs).
	if endHeight < 0 {
		cont, err := store.ContiguousRawBodyHeight(j, raw)
		if err != nil {
			return nil, err
		}
		if cont < 0 {
			if tip, terr := j.TipHeight(); terr == nil && tip > 50_000 && raw != nil {
				if probe, perr := raw.ProbeBundledContiguousTip(); perr == nil && probe >= 0 {
					cont = probe
				}
			}
		}
		if cont < 0 {
			return nil, fmt.Errorf("scan: no contiguous raw blocks")
		}
		endHeight = cont
	}
	if startHeight > endHeight {
		return nil, nil
	}
	return scanBlocksRangeTo(j, raw, tracked, pkhVer, shVer, startHeight, endHeight, txHexByID, priorReceives, nil, nil)
}

type blockBodyAt func(height int64, wantHash [32]byte) ([]byte, error)

// scanState is the per-rescan working set: tracked scripts plus the wallet UTXO map as
// it stands at the current scan height. Chunked catch-up reuses one state across chunks
// instead of rebuilding the UTXO map from persisted history on every 512-block window.
type scanState struct {
	scriptSet    map[string][]byte
	addrByScript map[string]string
	owned        map[[36]byte]walletCoin
	p2pkh        map[[20]byte]struct{}
	p2sh         map[[20]byte]struct{}
	pkhVer       byte
	shVer        byte
}

func newScanState(tracked [][]byte, pkhVer, shVer byte, priorReceives []ScannedTx) *scanState {
	st := &scanState{
		scriptSet:    make(map[string][]byte, len(tracked)),
		addrByScript: make(map[string]string, len(tracked)),
		owned:        make(map[[36]byte]walletCoin),
		p2pkh:        make(map[[20]byte]struct{}, len(tracked)),
		p2sh:         make(map[[20]byte]struct{}),
		pkhVer:       pkhVer,
		shVer:        shVer,
	}
	st.addScripts(tracked)
	seedOwnedFromPriorReceives(st.owned, priorReceives, st.scriptSet, st.addrByScript)
	return st
}

// addScripts tracks more scriptPubKeys for the blocks still to be scanned.
func (st *scanState) addScripts(pks [][]byte) {
	for _, pk := range pks {
		if len(pk) == 0 {
			continue
		}
		k := string(pk)
		if _, ok := st.scriptSet[k]; ok {
			continue
		}
		st.scriptSet[k] = pk
		st.addrByScript[k] = chain.ScriptPubKeyAddress(pk, st.pkhVer, st.shVer)
		if h, ok := p2pkhHash160(pk); ok {
			st.p2pkh[h] = struct{}{}
		} else if h, ok := p2shHash160(pk); ok {
			st.p2sh[h] = struct{}{}
		}
	}
}

func scanBlocksRangeTo(
	j *store.HeaderJournal,
	raw *store.RawBlockStore,
	tracked [][]byte,
	pkhVer, shVer byte,
	startHeight, endHeight int64,
	txHexByID map[string]string,
	priorReceives []ScannedTx,
	bodies blockBodyAt,
	filters *store.BlockFilterIndex,
) ([]ScannedTx, error) {
	st := newScanState(tracked, pkhVer, shVer, priorReceives)
	return scanBlocksWithState(j, raw, st, startHeight, endHeight, txHexByID, bodies, filters)
}

func scanBlocksWithState(
	j *store.HeaderJournal,
	raw *store.RawBlockStore,
	st *scanState,
	startHeight, endHeight int64,
	txHexByID map[string]string,
	bodies blockBodyAt,
	filters *store.BlockFilterIndex,
) ([]ScannedTx, error) {
	scriptSet, addrByScript, owned := st.scriptSet, st.addrByScript, st.owned
	filterThrough := int64(-1)
	var tracked [][]byte
	if filters != nil {
		filterThrough = filters.IndexedThrough()
		tracked = make([][]byte, 0, len(st.scriptSet))
		for _, pk := range st.scriptSet {
			tracked = append(tracked, pk)
		}
	}
	var out []ScannedTx
	for h := startHeight; h <= endHeight; h++ {
		// Every height is read by its header-chain hash. blk*.dat append order is
		// not height order (parallel download, refilled holes), so a body taken
		// from the file walk without this check can belong to another block.
		var id [32]byte
		if j != nil {
			h80, err := j.ReadHeaderAt(h)
			if err != nil {
				return nil, fmt.Errorf("scan header %d: %w", h, err)
			}
			id = pow.BlockHashLE(h80)
		} else if bodies == nil {
			return nil, fmt.Errorf("scan: missing chain data")
		}
		var err error
		if j != nil && filterCoversScanHeight(filterThrough, h) && filterSkipStoredBody(filters, id, tracked) {
			continue
		}
		var rawBlk []byte
		if bodies != nil {
			rawBlk, err = bodies(h, id)
		} else {
			rawBlk, err = raw.Get(id)
		}
		if err != nil {
			// One missing or unreadable body must not freeze wallet history.
			// Contiguous tip already claims this height; skip it and keep walking
			// so later coins are still found. Catch-up retries the same height a
			// few times before advancing the cursor past it.
			continue
		}
		// Core checks wallet scripts while deserializing. A per-byte search of the
		// raw block made a rescan with a large imported address set fall to about
		// 20 blocks/second. Look only at input outpoints and output scripts, and
		// fully decode the block when one of them is ours. A walk error falls
		// through to that decode so a layout miss cannot drop a coin.
		touches, walkErr := wire.BlockTouchesWallet(rawBlk, st)
		if walkErr == nil && !touches {
			continue
		}
		if err := wire.ForEachBlockTx(rawBlk, func(_ uint32, tx *wire.Tx) error {
			if tx == nil {
				return nil
			}
			// Hash lazily: most chain transactions touch no wallet script, and a
			// double-SHA256 plus hex encode per transaction dominated scan time.
			var hash [32]byte
			hashed := false
			txHash := func() [32]byte {
				if !hashed {
					hash = tx.TxHash()
					hashed = true
				}
				return hash
			}
			txid := ""
			displayID := func() string {
				if txid == "" {
					txid = mempool.TxIDDisplayHex(txHash())
				}
				return txid
			}
			var recvByAddr map[string]int64
			var spentTotal int64
			sendAddr := ""
			for _, in := range tx.Vin {
				if consensus.IsNullOutpoint(&in) {
					continue
				}
				key := walletOutpointKey(in.PrevHash, in.PrevIdx)
				coin, ok := owned[key]
				if !ok {
					continue
				}
				spentTotal += coin.value
				if sendAddr == "" {
					sendAddr = coin.addr
				}
				delete(owned, key)
			}
			for i, o := range tx.Vout {
				pk := o.PkScript
				if len(pk) == 0 {
					continue
				}
				if _, ok := scriptSet[string(pk)]; !ok {
					continue
				}
				addr := addrByScript[string(pk)]
				if addr == "" {
					continue
				}
				if recvByAddr == nil {
					recvByAddr = make(map[string]int64)
				}
				recvByAddr[addr] += o.Value
				key := walletOutpointKey(txHash(), uint32(i))
				owned[key] = walletCoin{value: o.Value, script: pk, addr: addr, height: h}
				out = append(out, ScannedTx{
					TxID: displayID(), Category: "receive", Address: addr,
					AmountKoinu: o.Value, Vout: uint32(i), BlockHeight: h,
				})
			}
			if spentTotal > 0 {
				var totalOut int64
				for _, o := range tx.Vout {
					totalOut += o.Value
				}
				feeKoinu := spentTotal - totalOut
				if feeKoinu < 0 {
					feeKoinu = 0
				}
				if sendAddr == "" {
					sendAddr = firstAddr(addrByScript)
				}
				dest := PaymentDestAddress(tx.Vout, scriptSet, st.pkhVer, st.shVer)
				if dest == "" {
					dest = sendAddr
				}
				sendAmt := SendDisplayKoinu(spentTotal, recvByAddr, sendAddr, tx.Vout, scriptSet)
				out = append(out, ScannedTx{
					TxID: displayID(), Category: "send", Address: dest,
					AmountKoinu: -sendAmt, FeeKoinu: feeKoinu, Vout: 0, BlockHeight: h,
				})
			}
			if txHexByID != nil && (spentTotal > 0 || len(recvByAddr) > 0) {
				if ser, err := tx.Serialize(); err == nil && len(ser) > 0 {
					txHexByID[displayID()] = hex.EncodeToString(ser)
				}
			}
			return nil
		}); err != nil {
			return nil, fmt.Errorf("scan parse %d: %w", h, err)
		}
	}
	return out, nil
}

func walletOutpointKey(hash [32]byte, idx uint32) [36]byte {
	var k [36]byte
	copy(k[:32], hash[:])
	binary.LittleEndian.PutUint32(k[32:], idx)
	return k
}

func firstAddr(m map[string]string) string {
	for _, a := range m {
		if a != "" {
			return a
		}
	}
	return ""
}

// TrackedScripts returns spend + watch scriptPubKeys for rescan (works when encrypted if watch-only).
func (w *Disk) TrackedScripts() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := make(map[string]struct{})
	var out [][]byte
	add := func(pk []byte) {
		if len(pk) == 0 {
			return
		}
		k := string(pk)
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, bytes.Clone(pk))
	}
	for _, s := range w.spendScriptsLocked() {
		add(s)
	}
	if len(out) == 0 {
		add(w.p2pkhScriptLocked())
	}
	for _, pk := range w.hdPubScripts {
		add(pk)
	}
	for _, pk := range w.importedPubScripts {
		add(pk)
	}
	for _, pk := range w.watchScripts {
		add(pk)
	}
	// Family addresses stay tracked while spend is locked, so receives still show a balance.
	// The script is rebuilt from the address. The seed is not required.
	for _, m := range w.familyMembers {
		add(familyP2PKH(m.Address))
	}
	return out
}

func p2pkhHash160(pk []byte) ([20]byte, bool) {
	var h [20]byte
	if len(pk) != 25 || pk[0] != 0x76 || pk[1] != 0xa9 || pk[2] != 0x14 || pk[23] != 0x88 || pk[24] != 0xac {
		return h, false
	}
	copy(h[:], pk[3:23])
	return h, true
}

func p2shHash160(pk []byte) ([20]byte, bool) {
	var h [20]byte
	if len(pk) != 23 || pk[0] != 0xa9 || pk[1] != 0x14 || pk[22] != 0x87 {
		return h, false
	}
	copy(h[:], pk[2:22])
	return h, true
}

// SpendsOutpoint implements wire.BlockWalletProbe. The owned map is the scan's
// live coin set, including coins found earlier in this rescan.
func (st *scanState) SpendsOutpoint(prev []byte, vout uint32) bool {
	if st == nil || len(prev) != 32 || len(st.owned) == 0 {
		return false
	}
	var k [36]byte
	copy(k[:32], prev)
	binary.LittleEndian.PutUint32(k[32:], vout)
	_, ok := st.owned[k]
	return ok
}

// TracksScript implements wire.BlockWalletProbe. Standard scripts use a hash
// map so a miss does not allocate a string per output.
func (st *scanState) TracksScript(pk []byte) bool {
	if st == nil || len(pk) == 0 {
		return false
	}
	if h, ok := p2pkhHash160(pk); ok {
		_, hit := st.p2pkh[h]
		return hit
	}
	if h, ok := p2shHash160(pk); ok {
		_, hit := st.p2sh[h]
		return hit
	}
	_, hit := st.scriptSet[string(pk)]
	return hit
}

// blockTouch is the connect-path probe. It does not build addresses.
type blockTouch struct {
	p2pkh map[[20]byte]struct{}
	p2sh  map[[20]byte]struct{}
	other map[string]struct{}
	owned map[[36]byte]walletCoin
}

func (b *blockTouch) SpendsOutpoint(prev []byte, vout uint32) bool {
	if b == nil || len(prev) != 32 || len(b.owned) == 0 {
		return false
	}
	var k [36]byte
	copy(k[:32], prev)
	binary.LittleEndian.PutUint32(k[32:], vout)
	_, ok := b.owned[k]
	return ok
}

func (b *blockTouch) TracksScript(pk []byte) bool {
	if b == nil || len(pk) == 0 {
		return false
	}
	if h, ok := p2pkhHash160(pk); ok {
		_, hit := b.p2pkh[h]
		return hit
	}
	if h, ok := p2shHash160(pk); ok {
		_, hit := b.p2sh[h]
		return hit
	}
	_, hit := b.other[string(pk)]
	return hit
}

// blockMayContainWallet reports whether a full decode could change wallet state.
// An unreadable block returns true so the caller still runs that decode.
func blockMayContainWallet(rawBlk []byte, tracked [][]byte, owned map[[36]byte]walletCoin) bool {
	if len(tracked) == 0 && len(owned) == 0 {
		return false
	}
	p := &blockTouch{
		p2pkh: make(map[[20]byte]struct{}, len(tracked)),
		p2sh:  make(map[[20]byte]struct{}),
		other: make(map[string]struct{}),
		owned: owned,
	}
	for _, pk := range tracked {
		if len(pk) == 0 {
			continue
		}
		if h, ok := p2pkhHash160(pk); ok {
			p.p2pkh[h] = struct{}{}
		} else if h, ok := p2shHash160(pk); ok {
			p.p2sh[h] = struct{}{}
		} else {
			p.other[string(pk)] = struct{}{}
		}
	}
	hit, err := wire.BlockTouchesWallet(rawBlk, p)
	if err != nil {
		return true
	}
	return hit
}
