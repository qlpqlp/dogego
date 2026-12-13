// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/pebble"

	"dogego/wire"
)

// TxIndex maps confirmed transaction ids to block location and optional serialized tx
// bytes (v2 entries). Entries live in the shared Pebble index database (see index_db.go),
// written as one batch per block like Core's -txindex. The legacy one-file-per-txid tree
// under indexes/tx is kept as a read-only fallback for lookups.
type TxIndex struct {
	root string // legacy flat-file dir (read-only fallback); RootDir() keeps returning it
	db   *indexDB
	mu   sync.Mutex
	// EmbedTx when true writes v2 entries (block hash + tx index + serialized tx).
	// When false, only 36-byte pointers are stored; txs load from raw block store (smaller disk).
	EmbedTx bool

	statsCache *txIndexStatsCache
}

// Meta counter names (decimal ASCII values under m/).
const (
	txMetaCount   = "tx/count"
	txMetaBytes   = "tx/bytes"
	txMetaLegacy  = "tx/legacy"
	txMetaV2      = "tx/v2"
	txMetaThrough = "tx/through"
	txMetaUpgrade = "tx/upgrade_cursor"
)

var txKeyPrefix = []byte("t/")

// RootDir returns the legacy tx index directory path (indexes/tx). Callers derive the
// chain data dir from it, so the value is kept even though entries live in indexes/db.
func (x *TxIndex) RootDir() string {
	if x == nil {
		return ""
	}
	return x.root
}

// OpenTxIndex opens the tx index for <chainDataDir> (v2 embedded entries).
func OpenTxIndex(chainDataDir string) (*TxIndex, error) {
	return OpenTxIndexWithOpts(chainDataDir, true)
}

// OpenTxIndexWithOpts opens the tx index; embedTx controls v2 embedded tx bytes vs offset-only entries.
func OpenTxIndexWithOpts(chainDataDir string, embedTx bool) (*TxIndex, error) {
	d := filepath.Join(chainDataDir, "indexes", "tx")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	db, err := openIndexDB(chainDataDir)
	if err != nil {
		return nil, err
	}
	return &TxIndex{root: d, db: db, EmbedTx: embedTx}, nil
}

// TxIDIndexFileNameLE returns the legacy indexes/tx filename for a wire-order tx hash (tests / operators).
func TxIDIndexFileNameLE(h [32]byte) string {
	return txidRPCFileName(h)
}

func txidRPCFileName(h [32]byte) string {
	b := make([]byte, 32)
	for i := 0; i < 32; i++ {
		b[i] = h[31-i]
	}
	return strings.ToLower(hex.EncodeToString(b))
}

func txKey(wireHash [32]byte) []byte {
	k := make([]byte, 0, 2+32)
	k = append(k, txKeyPrefix...)
	return append(k, wireHash[:]...)
}

// txKeyFromDisplayHex converts a 64-hex RPC txid into the DB key.
func txKeyFromDisplayHex(txidHex string) ([]byte, bool) {
	h, ok := wireHashFromDisplay(txidHex)
	if !ok {
		return nil, false
	}
	return txKey(h), true
}

// IndexBlock records each tx in this serialized block payload (one batch, idempotent).
func (x *TxIndex) IndexBlock(blockHashLE [32]byte, raw []byte) error {
	if x == nil {
		return nil
	}
	batch := x.db.db.NewBatch()
	defer batch.Close()
	var dFiles, dBytes, dLegacy, dV2 int64
	err := wire.ForEachBlockTx(raw, func(i uint32, tx *wire.Tx) error {
		ser, err := tx.Serialize()
		if err != nil {
			return fmt.Errorf("tx index serialize: %w", err)
		}
		if len(ser) > 4_000_000 {
			return fmt.Errorf("tx index: tx too large %d bytes", len(ser))
		}
		var txRaw []byte
		if x.EmbedTx {
			txRaw = ser
		}
		entry := encodeTxIndexEntry(blockHashLE, i, txRaw)
		key := txKey(tx.TxHash())
		prev, had, gerr := x.db.get(key)
		if gerr != nil {
			return gerr
		}
		if had {
			if len(prev) == len(entry) && string(prev) == string(entry) {
				return nil
			}
			dBytes += int64(len(entry)) - int64(len(prev))
			if len(prev) == txIndexMetaLen {
				dLegacy--
			} else {
				dV2--
			}
		} else {
			dFiles++
			dBytes += int64(len(entry))
		}
		if len(entry) == txIndexMetaLen {
			dLegacy++
		} else {
			dV2++
		}
		return batch.Set(key, entry, nil)
	})
	if err != nil {
		return err
	}
	if batch.Empty() {
		return nil
	}
	x.db.statsMu.Lock()
	defer x.db.statsMu.Unlock()
	x.db.loadTxStatsLocked()
	x.db.txCount += dFiles
	x.db.txBytes += dBytes
	x.db.txLegacy += dLegacy
	x.db.txV2 += dV2
	x.db.putTxStatsLocked(batch)
	return batch.Commit(pebble.NoSync)
}

// IndexBlockAppend records txs without a point-read per txid. Repair scans use
// this so a one-pass index of stored bodies stays sequential. Stats can overcount
// if the tx was already indexed; lookups stay correct.
func (x *TxIndex) IndexBlockAppend(blockHashLE [32]byte, raw []byte) error {
	if x == nil {
		return nil
	}
	batch := x.db.db.NewBatch()
	defer batch.Close()
	err := wire.ForEachBlockTx(raw, func(i uint32, tx *wire.Tx) error {
		if tx == nil {
			return nil
		}
		var txRaw []byte
		if x.EmbedTx {
			ser, serr := tx.Serialize()
			if serr != nil {
				return serr
			}
			txRaw = ser
		}
		return batch.Set(txKey(tx.TxHash()), encodeTxIndexEntry(blockHashLE, i, txRaw), nil)
	})
	if err != nil || batch.Empty() {
		return err
	}
	return batch.Commit(pebble.NoSync)
}

// hasTx reports whether the wire-order tx hash is in the database (legacy files are not consulted).
func (x *TxIndex) hasTx(wireHash [32]byte) bool {
	if x == nil {
		return false
	}
	return x.db.has(txKey(wireHash))
}

// Lookup returns block hash (LE) and tx index for a confirmed txid (64 hex, any case).
func (x *TxIndex) Lookup(txidHex string) (blockHashLE [32]byte, txIndex uint32, err error) {
	hit, err := x.LookupHit(txidHex)
	if err != nil {
		return [32]byte{}, 0, err
	}
	return hit.BlockHashLE, hit.TxIndex, nil
}

// LookupHit returns index metadata and optional serialized tx (v2 entries).
// Database first; the legacy per-txid file is read only on a miss.
func (x *TxIndex) LookupHit(txidHex string) (TxIndexHit, error) {
	var empty TxIndexHit
	if x == nil {
		return empty, fmt.Errorf("tx index disabled")
	}
	txidHex = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(txidHex), "0x"))
	if len(txidHex) != 64 {
		return empty, fmt.Errorf("txid must be 64 hex characters")
	}
	for _, c := range txidHex {
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return empty, fmt.Errorf("txid must be hex")
	}
	key, _ := txKeyFromDisplayHex(txidHex)
	if data, ok, err := x.db.get(key); err != nil {
		return empty, err
	} else if ok {
		return decodeTxIndexEntry(data)
	}
	data, err := os.ReadFile(filepath.Join(x.root, txidHex))
	if err != nil {
		if os.IsNotExist(err) {
			return empty, fmt.Errorf("transaction not in local index (need the block stored under rawblocks/)")
		}
		return empty, err
	}
	return decodeTxIndexEntry(data)
}

// RemoveBlockTxs deletes the tx index entries of one block, addressed by the txids
// in its serialized payload. Cost is O(txs in block).
func (x *TxIndex) RemoveBlockTxs(blockHashLE [32]byte, rawBlock []byte) error {
	if x == nil {
		return nil
	}
	batch := x.db.db.NewBatch()
	defer batch.Close()
	var dFiles, dBytes, dLegacy, dV2 int64
	err := wire.ForEachBlockTx(rawBlock, func(_ uint32, tx *wire.Tx) error {
		hash := tx.TxHash()
		key := txKey(hash)
		data, ok, err := x.db.get(key)
		if err != nil {
			return err
		}
		if ok && len(data) >= txIndexMetaLen {
			var got [32]byte
			copy(got[:], data[:32])
			if got == blockHashLE {
				if err := batch.Delete(key, nil); err != nil {
					return err
				}
				dFiles--
				dBytes -= int64(len(data))
				if len(data) == txIndexMetaLen {
					dLegacy--
				} else {
					dV2--
				}
			}
		}
		// Legacy flat file for the same txid (read-only fallback): drop it too so a
		// lookup after a reorg does not resurrect the disconnected block.
		path := filepath.Join(x.root, txidRPCFileName(hash))
		if legacy, rerr := os.ReadFile(path); rerr == nil && len(legacy) >= txIndexMetaLen {
			var got [32]byte
			copy(got[:], legacy[:32])
			if got == blockHashLE {
				if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
					return rmErr
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if batch.Empty() {
		return nil
	}
	x.db.statsMu.Lock()
	defer x.db.statsMu.Unlock()
	x.db.loadTxStatsLocked()
	x.db.txCount += dFiles
	x.db.txBytes += dBytes
	x.db.txLegacy += dLegacy
	x.db.txV2 += dV2
	x.db.clampTxStatsLocked()
	x.db.putTxStatsLocked(batch)
	return batch.Commit(pebble.NoSync)
}

// PruneTxIndexForBlock removes txIx entries for block id using its stored payload
// (call before raw.Remove). When the payload is not on disk the entries cannot be
// enumerated cheaply; they are left and overwritten when the replacement block is indexed.
func PruneTxIndexForBlock(raw *RawBlockStore, txIx *TxIndex, id [32]byte) error {
	if raw == nil || txIx == nil {
		return nil
	}
	body, err := raw.Get(id)
	if err != nil || len(body) == 0 {
		return nil
	}
	return txIx.RemoveBlockTxs(id, body)
}

// RemoveBlock deletes tx index entries that point at blockHashLE (full index scan;
// operator/offline use only - never on a live header or recovery path).
func (x *TxIndex) RemoveBlock(blockHashLE [32]byte) error {
	if x == nil {
		return nil
	}
	it, err := x.db.db.NewIter(&pebble.IterOptions{LowerBound: txKeyPrefix, UpperBound: prefixUpperBound(txKeyPrefix)})
	if err != nil {
		return err
	}
	batch := x.db.db.NewBatch()
	defer batch.Close()
	var dFiles, dBytes, dLegacy, dV2 int64
	for ok := it.First(); ok; ok = it.Next() {
		v := it.Value()
		if len(v) < txIndexMetaLen {
			continue
		}
		var got [32]byte
		copy(got[:], v[:32])
		if got != blockHashLE {
			continue
		}
		if err := batch.Delete(append([]byte(nil), it.Key()...), nil); err != nil {
			_ = it.Close()
			return err
		}
		dFiles--
		dBytes -= int64(len(v))
		if len(v) == txIndexMetaLen {
			dLegacy--
		} else {
			dV2--
		}
	}
	if err := it.Close(); err != nil {
		return err
	}
	if batch.Empty() {
		return nil
	}
	x.db.statsMu.Lock()
	defer x.db.statsMu.Unlock()
	x.db.loadTxStatsLocked()
	x.db.txCount += dFiles
	x.db.txBytes += dBytes
	x.db.txLegacy += dLegacy
	x.db.txV2 += dV2
	x.db.clampTxStatsLocked()
	x.db.putTxStatsLocked(batch)
	return batch.Commit(pebble.Sync)
}

// IndexedThrough returns the highest height the background catch-up has indexed
// contiguously from genesis, or -1 when unknown. Persisted so a restart resumes
// instead of re-reading every stored block from height 0.
func (x *TxIndex) IndexedThrough() int64 {
	if x == nil {
		return -1
	}
	n, ok := x.db.metaInt(txMetaThrough)
	if !ok {
		return -1
	}
	return n
}

// SetIndexedThrough persists the catch-up watermark (see IndexedThrough).
func (x *TxIndex) SetIndexedThrough(h int64) error {
	if x == nil {
		return nil
	}
	if h < -1 {
		h = -1
	}
	return x.db.setMetaInt(txMetaThrough, h)
}

// ClampIndexedThrough lowers the watermark after blocks above h were removed.
func (x *TxIndex) ClampIndexedThrough(h int64) {
	if x == nil {
		return
	}
	if cur := x.IndexedThrough(); cur > h {
		_ = x.SetIndexedThrough(h)
	}
}

// Stats returns the number of indexed txids and their total entry bytes (counters; instant).
func (x *TxIndex) Stats() (files int, totalBytes int64, err error) {
	if x == nil {
		return 0, 0, fmt.Errorf("nil tx index")
	}
	x.db.statsMu.Lock()
	defer x.db.statsMu.Unlock()
	x.db.loadTxStatsLocked()
	return int(x.db.txCount), x.db.txBytes, nil
}

// txIndexStatsCache is kept for API compatibility; counters make every call instant.
type txIndexStatsCache struct {
	mu sync.Mutex
}

// CachedStats returns Stats. The ttl argument is accepted for compatibility: entry
// counters live in the database, so there is no directory scan to cache.
func (x *TxIndex) CachedStats(ttl time.Duration) (files int, totalBytes int64, err error) {
	_ = ttl
	return x.Stats()
}

// DiskUsage returns the approximate on-disk size of the shared index database.
func (x *TxIndex) DiskUsage() int64 {
	if x == nil {
		return 0
	}
	return x.db.diskUsage()
}

// Close releases this handle's reference on the shared index database.
func (x *TxIndex) Close() error {
	if x == nil || x.db == nil {
		return nil
	}
	return x.db.release()
}

// DeleteIndexedTxForTest removes one txid (tests simulating a sparse hole).
func (x *TxIndex) DeleteIndexedTxForTest(wireHash [32]byte) error {
	return x.deleteTxForTest(wireHash)
}

// deleteTxForTest removes one txid from the database (tests simulating a sparse hole).
func (x *TxIndex) deleteTxForTest(wireHash [32]byte) error {
	if x == nil {
		return nil
	}
	data, ok, err := x.db.get(txKey(wireHash))
	if err != nil || !ok {
		return err
	}
	if err := x.db.db.Delete(txKey(wireHash), pebble.Sync); err != nil {
		return err
	}
	dLegacy, dV2 := int64(0), int64(0)
	if len(data) == txIndexMetaLen {
		dLegacy = -1
	} else {
		dV2 = -1
	}
	x.adjustStats(-1, -int64(len(data)))
	x.db.statsMu.Lock()
	x.db.txLegacy += dLegacy
	x.db.txV2 += dV2
	x.db.clampTxStatsLocked()
	_ = x.db.setMetaInt(txMetaLegacy, x.db.txLegacy)
	_ = x.db.setMetaInt(txMetaV2, x.db.txV2)
	x.db.statsMu.Unlock()
	return nil
}

// putTxEntryForTest writes one raw entry (tests planting a legacy 36-byte pointer).
func (x *TxIndex) putTxEntryForTest(wireHash [32]byte, entry []byte) error {
	if x == nil {
		return nil
	}
	if err := x.db.db.Set(txKey(wireHash), entry, pebble.Sync); err != nil {
		return err
	}
	dLeg, dV2 := int64(0), int64(0)
	if len(entry) == txIndexMetaLen {
		dLeg = 1
	} else {
		dV2 = 1
	}
	x.adjustStats(1, int64(len(entry)))
	x.db.statsMu.Lock()
	x.db.txLegacy += dLeg
	x.db.txV2 += dV2
	_ = x.db.setMetaInt(txMetaLegacy, x.db.txLegacy)
	_ = x.db.setMetaInt(txMetaV2, x.db.txV2)
	x.db.statsMu.Unlock()
	return nil
}

// adjustStats applies an incremental delta (tests and any leftover writer path).
func (x *TxIndex) adjustStats(dFiles int, dBytes int64) {
	if x == nil || (dFiles == 0 && dBytes == 0) {
		return
	}
	x.db.statsMu.Lock()
	defer x.db.statsMu.Unlock()
	x.db.loadTxStatsLocked()
	x.db.txCount += int64(dFiles)
	x.db.txBytes += dBytes
	x.db.clampTxStatsLocked()
	_ = x.db.setMetaInt(txMetaCount, x.db.txCount)
	_ = x.db.setMetaInt(txMetaBytes, x.db.txBytes)
}
