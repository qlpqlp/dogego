// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cockroachdb/pebble"

	"dogego/chain"
	"dogego/wire"
)

const (
	addrRecvRecordLen  = 60
	addrSpendRecordLen = 96
	outSpendRecordLen  = 48
)

// AddrIndex maps hash160 to receive/spend history and outpoint spends for explorer lookups.
// Records live in the shared Pebble index database (index_db.go), keyed so one address's
// history is a contiguous, height-ordered key range and re-indexing a block is idempotent.
// The legacy indexes/addr/{recv,spend,outspend} file trees are no longer read: they were
// one file per address / per spent outpoint, appended without de-duplication, so a restart
// of the catch-up worker duplicated history. The background worker rebuilds the index.
type AddrIndex struct {
	recvRoot  string // legacy dirs, kept only so RootDir() stays stable
	spendRoot string
	outRoot   string
	db        *indexDB
	mu        sync.Mutex

	txIx *TxIndex
	raw  *RawBlockStore
}

var (
	addrRecvPrefix  = []byte("r/")
	addrSpendPrefix = []byte("s/")
	addrOutPrefix   = []byte("o/")
)

func addrRecvKey(h160 [20]byte, height int64, txIndex, vout uint32) []byte {
	k := make([]byte, 0, 2+20+8+4+4)
	k = append(k, addrRecvPrefix...)
	k = append(k, h160[:]...)
	var hb [8]byte
	putBE64(hb[:], uint64(height))
	k = append(k, hb[:]...)
	var ib [4]byte
	putBE32(ib[:], txIndex)
	k = append(k, ib[:]...)
	putBE32(ib[:], vout)
	return append(k, ib[:]...)
}

func addrSpendKey(h160 [20]byte, height int64, txIndex, vin uint32) []byte {
	k := make([]byte, 0, 2+20+8+4+4)
	k = append(k, addrSpendPrefix...)
	k = append(k, h160[:]...)
	var hb [8]byte
	putBE64(hb[:], uint64(height))
	k = append(k, hb[:]...)
	var ib [4]byte
	putBE32(ib[:], txIndex)
	k = append(k, ib[:]...)
	putBE32(ib[:], vin)
	return append(k, ib[:]...)
}

func addrOutKey(prevHash [32]byte, prevVout uint32) []byte {
	k := make([]byte, 0, 2+32+4)
	k = append(k, addrOutPrefix...)
	k = append(k, prevHash[:]...)
	var ib [4]byte
	putBE32(ib[:], prevVout)
	return append(k, ib[:]...)
}

func addrHistoryPrefix(prefix []byte, h160 [20]byte) []byte {
	k := make([]byte, 0, len(prefix)+20)
	k = append(k, prefix...)
	return append(k, h160[:]...)
}

// AddrReceiveHit is one indexed output paying hash160.
type AddrReceiveHit struct {
	Height  int64
	TxIndex uint32
	Vout    uint32
	Value   int64
	TxID    string
}

// AddrSpendHit is one indexed input spending a prevout that paid hash160.
type AddrSpendHit struct {
	Height   int64
	TxIndex  uint32
	Vin      uint32
	Value    int64
	TxID     string
	PrevTxID string
	PrevVout uint32
}

// OutpointSpendHit locates the spend of a prevout.
type OutpointSpendHit struct {
	Height  int64
	TxIndex uint32
	Vin     uint32
	TxID    string
}

// OpenAddrIndex creates indexes/addr/{recv,spend,outspend} under chain data dir.
func OpenAddrIndex(chainDataDir string) (*AddrIndex, error) {
	base := filepath.Join(chainDataDir, "indexes", "addr")
	for _, sub := range []string{"recv", "spend", "outspend"} {
		if err := os.MkdirAll(filepath.Join(base, sub), 0o700); err != nil {
			return nil, err
		}
	}
	db, err := openIndexDB(chainDataDir)
	if err != nil {
		return nil, err
	}
	return &AddrIndex{
		recvRoot:  filepath.Join(base, "recv"),
		spendRoot: filepath.Join(base, "spend"),
		outRoot:   filepath.Join(base, "outspend"),
		db:        db,
	}, nil
}

// SetResolver wires tx index + raw blocks for cross-block prevout resolution during indexing.
func (a *AddrIndex) SetResolver(txIx *TxIndex, raw *RawBlockStore) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.txIx = txIx
	a.raw = raw
	a.mu.Unlock()
}

// RootDir returns indexes/addr.
func (a *AddrIndex) RootDir() string {
	if a == nil {
		return ""
	}
	return filepath.Dir(a.recvRoot)
}

// HasAny reports whether any address index record exists.
func (a *AddrIndex) HasAny() bool {
	if a == nil {
		return false
	}
	return a.db.hasPrefix(addrRecvPrefix) || a.db.hasPrefix(addrSpendPrefix) || a.db.hasPrefix(addrOutPrefix)
}

// ClearAddrIndex drops every address index record and removes legacy per-file entries.
func ClearAddrIndex(a *AddrIndex) error {
	if a == nil {
		return fmt.Errorf("nil addr index")
	}
	for _, p := range [][]byte{addrRecvPrefix, addrSpendPrefix, addrOutPrefix} {
		if err := a.db.deletePrefix(p); err != nil {
			return err
		}
	}
	for _, root := range []string{a.recvRoot, a.spendRoot, a.outRoot} {
		if err := removeLegacyIndexFiles(root); err != nil {
			return err
		}
	}
	return nil
}

func pkScriptHash160(pkScript []byte) ([20]byte, bool) {
	var h [20]byte
	if len(pkScript) == 25 && pkScript[0] == 0x76 && pkScript[1] == 0xa9 && pkScript[2] == 0x14 && pkScript[23] == 0x88 && pkScript[24] == 0xac {
		copy(h[:], pkScript[3:23])
		return h, true
	}
	if len(pkScript) == 23 && pkScript[0] == 0xa9 && pkScript[1] == 0x14 && pkScript[22] == 0x87 {
		copy(h[:], pkScript[2:22])
		return h, true
	}
	return h, false
}

func blockHeightFromRaw(raw []byte) int64 {
	tx, _, err := wire.ReadTxAtIndex(raw, 0)
	if err != nil || tx == nil || len(tx.Vin) == 0 {
		return -1
	}
	if h, ok := coinbaseHeightFromScript(tx.Vin[0].Script); ok {
		return h
	}
	return -1
}

func coinbaseHeightFromScript(script []byte) (int64, bool) {
	if len(script) < 1 {
		return 0, false
	}
	n := int(script[0])
	if n >= 1 && n <= 4 && len(script) >= 1+n {
		var h int64
		for i := 0; i < n; i++ {
			h |= int64(script[1+i]) << (8 * i)
		}
		return h, true
	}
	if len(script) >= 5 && script[0] == 4 {
		return int64(binary.LittleEndian.Uint32(script[1:5])), true
	}
	return 0, false
}

func encodeRecvRecord(height int64, txIndex, vout uint32, value int64, txHash [32]byte) []byte {
	b := make([]byte, addrRecvRecordLen)
	binary.LittleEndian.PutUint64(b[0:8], uint64(height))
	binary.LittleEndian.PutUint32(b[8:12], txIndex)
	binary.LittleEndian.PutUint32(b[12:16], vout)
	binary.LittleEndian.PutUint64(b[16:24], uint64(value))
	copy(b[24:56], txHash[:])
	return b
}

func decodeRecvRecord(b []byte) (AddrReceiveHit, bool) {
	if len(b) < addrRecvRecordLen {
		return AddrReceiveHit{}, false
	}
	var txHash [32]byte
	copy(txHash[:], b[24:56])
	return AddrReceiveHit{
		Height:  int64(binary.LittleEndian.Uint64(b[0:8])),
		TxIndex: binary.LittleEndian.Uint32(b[8:12]),
		Vout:    binary.LittleEndian.Uint32(b[12:16]),
		Value:   int64(binary.LittleEndian.Uint64(b[16:24])),
		TxID:    txidRPCFileName(txHash),
	}, true
}

func encodeSpendRecord(height int64, txIndex, vin uint32, value int64, txHash, prevHash [32]byte, prevVout uint32) []byte {
	b := make([]byte, addrSpendRecordLen)
	binary.LittleEndian.PutUint64(b[0:8], uint64(height))
	binary.LittleEndian.PutUint32(b[8:12], txIndex)
	binary.LittleEndian.PutUint32(b[12:16], vin)
	binary.LittleEndian.PutUint64(b[16:24], uint64(value))
	copy(b[24:56], txHash[:])
	copy(b[56:88], prevHash[:])
	binary.LittleEndian.PutUint32(b[88:92], prevVout)
	return b
}

func decodeSpendRecord(b []byte) (AddrSpendHit, bool) {
	if len(b) < addrSpendRecordLen {
		return AddrSpendHit{}, false
	}
	var txHash, prevHash [32]byte
	copy(txHash[:], b[24:56])
	copy(prevHash[:], b[56:88])
	return AddrSpendHit{
		Height:   int64(binary.LittleEndian.Uint64(b[0:8])),
		TxIndex:  binary.LittleEndian.Uint32(b[8:12]),
		Vin:      binary.LittleEndian.Uint32(b[12:16]),
		Value:    int64(binary.LittleEndian.Uint64(b[16:24])),
		TxID:     txidRPCFileName(txHash),
		PrevTxID: txidRPCFileName(prevHash),
		PrevVout: binary.LittleEndian.Uint32(b[88:92]),
	}, true
}

func encodeOutSpendRecord(height int64, txIndex, vin uint32, txHash [32]byte) []byte {
	b := make([]byte, outSpendRecordLen)
	binary.LittleEndian.PutUint64(b[0:8], uint64(height))
	binary.LittleEndian.PutUint32(b[8:12], txIndex)
	binary.LittleEndian.PutUint32(b[12:16], vin)
	copy(b[16:48], txHash[:])
	return b
}

func decodeOutSpendRecord(b []byte) (OutpointSpendHit, bool) {
	if len(b) < outSpendRecordLen {
		return OutpointSpendHit{}, false
	}
	var txHash [32]byte
	copy(txHash[:], b[16:48])
	return OutpointSpendHit{
		Height:  int64(binary.LittleEndian.Uint64(b[0:8])),
		TxIndex: binary.LittleEndian.Uint32(b[8:12]),
		Vin:     binary.LittleEndian.Uint32(b[12:16]),
		TxID:    txidRPCFileName(txHash),
	}, true
}

func wireHashFromDisplay(txid string) ([32]byte, bool) {
	txid = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(txid, "0x")))
	if len(txid) != 64 {
		return [32]byte{}, false
	}
	b, err := hex.DecodeString(txid)
	if err != nil || len(b) != 32 {
		return [32]byte{}, false
	}
	var h [32]byte
	for i := 0; i < 32; i++ {
		h[i] = b[31-i]
	}
	return h, true
}

func (a *AddrIndex) resolvePrevout(prevHash [32]byte, prevVout uint32, blockTx map[[32]byte]*wire.Tx) (value int64, pkScript []byte, ok bool) {
	if tx, inBlock := blockTx[prevHash]; inBlock && int(prevVout) < len(tx.Vout) {
		o := tx.Vout[prevVout]
		return o.Value, append([]byte(nil), o.PkScript...), true
	}
	prevID := txidRPCFileName(prevHash)
	a.mu.Lock()
	txIx := a.txIx
	raw := a.raw
	a.mu.Unlock()
	if txIx != nil && raw != nil {
		if val, spk, ok := LoadIndexedTxVout(txIx, raw, prevID, prevVout); ok {
			return val, spk, true
		}
		if tx, err := LoadIndexedTx(txIx, raw, prevID); err == nil && int(prevVout) < len(tx.Vout) {
			o := tx.Vout[prevVout]
			return o.Value, append([]byte(nil), o.PkScript...), true
		}
	}
	return 0, nil, false
}

// IndexBlock writes receive/spend/outspend records for one stored block payload in a
// single batch. Keys are derived from (height, tx position, vout/vin), so indexing the
// same block twice is a no-op rather than a duplicate.
func (a *AddrIndex) IndexBlock(_ [32]byte, raw []byte) error {
	if a == nil {
		return nil
	}
	height := blockHeightFromRaw(raw)
	var txs []*wire.Tx
	if err := wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
		txs = append(txs, tx)
		return nil
	}); err != nil {
		return err
	}
	blockTx := make(map[[32]byte]*wire.Tx, len(txs))
	for _, tx := range txs {
		blockTx[tx.TxHash()] = tx
	}
	batch := a.db.db.NewBatch()
	defer batch.Close()
	for ti, tx := range txs {
		txHash := tx.TxHash()
		for vi, o := range tx.Vout {
			h160, ok := pkScriptHash160(o.PkScript)
			if !ok {
				continue
			}
			if err := batch.Set(addrRecvKey(h160, height, uint32(ti), uint32(vi)), encodeRecvRecord(height, uint32(ti), uint32(vi), o.Value, txHash), nil); err != nil {
				return fmt.Errorf("addr recv index: %w", err)
			}
		}
		for vi, in := range tx.Vin {
			var z [32]byte
			if in.PrevHash == z && in.PrevIdx == 0xffffffff {
				continue
			}
			if err := batch.Set(addrOutKey(in.PrevHash, in.PrevIdx), encodeOutSpendRecord(height, uint32(ti), uint32(vi), txHash), nil); err != nil {
				return fmt.Errorf("outspend index: %w", err)
			}
			val, spk, ok := a.resolvePrevout(in.PrevHash, in.PrevIdx, blockTx)
			if !ok {
				continue
			}
			h160, ok := pkScriptHash160(spk)
			if !ok {
				continue
			}
			if err := batch.Set(addrSpendKey(h160, height, uint32(ti), uint32(vi)), encodeSpendRecord(height, uint32(ti), uint32(vi), val, txHash, in.PrevHash, in.PrevIdx), nil); err != nil {
				return fmt.Errorf("addr spend index: %w", err)
			}
		}
	}
	if batch.Empty() {
		return nil
	}
	return batch.Commit(pebble.NoSync)
}

// readAddrRecordsNewestFirst pages one address's height-ordered key range newest-first.
// total is the number of records for the address (bounded prefix scan).
func (a *AddrIndex) readAddrRecordsNewestFirst(prefix []byte, h160 [20]byte, recLen, offset, limit int, decode func([]byte) (any, bool)) ([]any, int, error) {
	if recLen <= 0 {
		return nil, 0, fmt.Errorf("addrindex: invalid record length %d", recLen)
	}
	p := addrHistoryPrefix(prefix, h160)
	total, err := a.db.countPrefix(p)
	if err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return nil, total, nil
	}
	want := limit
	if want <= 0 || want > total-offset {
		want = total - offset
	}
	it, err := a.db.db.NewIter(&pebble.IterOptions{LowerBound: p, UpperBound: prefixUpperBound(p)})
	if err != nil {
		return nil, total, err
	}
	defer it.Close()
	out := make([]any, 0, want)
	skipped := 0
	for ok := it.Last(); ok && len(out) < want; ok = it.Prev() {
		if skipped < offset {
			skipped++
			continue
		}
		v := it.Value()
		if len(v) < recLen {
			continue
		}
		if rec, ok := decode(v[:recLen]); ok {
			out = append(out, rec)
		}
	}
	return out, total, it.Error()
}

// LookupReceives returns receive hits for hash160 newest-first with offset/limit paging.
func (a *AddrIndex) LookupReceives(h160 [20]byte, offset, limit int) (hits []AddrReceiveHit, total int, err error) {
	if a == nil {
		return nil, 0, fmt.Errorf("addr index disabled")
	}
	raw, total, err := a.readAddrRecordsNewestFirst(addrRecvPrefix, h160, addrRecvRecordLen, offset, limit, func(b []byte) (any, bool) {
		h, ok := decodeRecvRecord(b)
		return h, ok
	})
	if err != nil {
		return nil, 0, err
	}
	hits = make([]AddrReceiveHit, 0, len(raw))
	for _, v := range raw {
		if h, ok := v.(AddrReceiveHit); ok {
			hits = append(hits, h)
		}
	}
	return hits, total, nil
}

// LookupSpends returns spend hits for hash160 newest-first with offset/limit paging.
func (a *AddrIndex) LookupSpends(h160 [20]byte, offset, limit int) (hits []AddrSpendHit, total int, err error) {
	if a == nil {
		return nil, 0, fmt.Errorf("addr index disabled")
	}
	raw, total, err := a.readAddrRecordsNewestFirst(addrSpendPrefix, h160, addrSpendRecordLen, offset, limit, func(b []byte) (any, bool) {
		h, ok := decodeSpendRecord(b)
		return h, ok
	})
	if err != nil {
		return nil, 0, err
	}
	hits = make([]AddrSpendHit, 0, len(raw))
	for _, v := range raw {
		if h, ok := v.(AddrSpendHit); ok {
			hits = append(hits, h)
		}
	}
	return hits, total, nil
}

// LookupOutpointSpend finds the spend of prevTxid:prevVout from the outspend index.
func (a *AddrIndex) LookupOutpointSpend(prevTxid string, prevVout int) (OutpointSpendHit, bool) {
	if a == nil || prevVout < 0 {
		return OutpointSpendHit{}, false
	}
	prevHash, ok := wireHashFromDisplay(prevTxid)
	if !ok {
		return OutpointSpendHit{}, false
	}
	b, ok, err := a.db.get(addrOutKey(prevHash, uint32(prevVout)))
	if err != nil || !ok || len(b) < outSpendRecordLen {
		return OutpointSpendHit{}, false
	}
	hit, ok := decodeOutSpendRecord(b[:outSpendRecordLen])
	return hit, ok
}

// Close releases this handle's reference on the shared index database.
func (a *AddrIndex) Close() error {
	if a == nil || a.db == nil {
		return nil
	}
	return a.db.release()
}

// Hash160FromAddress decodes a base58 address to hash160 (any network version).
func Hash160FromAddress(address string) ([20]byte, bool) {
	address = strings.TrimSpace(address)
	if address == "" {
		return [20]byte{}, false
	}
	_, h, err := chain.Base58CheckDecode(address)
	if err != nil {
		return [20]byte{}, false
	}
	return h, true
}
