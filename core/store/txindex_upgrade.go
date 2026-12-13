// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"

	"github.com/cockroachdb/pebble"

	"dogego/wire"
)

// FormatStats counts legacy (36-byte pointer) and v2 (embedded tx) entries in the tx index.
func (x *TxIndex) FormatStats() (legacy, v2 int, err error) {
	if x == nil {
		return 0, 0, fmt.Errorf("nil tx index")
	}
	x.db.statsMu.Lock()
	defer x.db.statsMu.Unlock()
	x.db.loadTxStatsLocked()
	return int(x.db.txLegacy), int(x.db.txV2), nil
}

func validTxIndexFileName(name string) bool {
	for _, c := range name {
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return false
	}
	return true
}

// UpgradeLegacyEntries rewrites up to maxFiles 36-byte entries with the embedded serialized
// tx (v2). The scan resumes from a persisted cursor so periodic batches walk the key space
// once instead of restarting from the first key every call.
func (x *TxIndex) UpgradeLegacyEntries(raw *RawBlockStore, maxFiles int) (upgraded int, err error) {
	if x == nil {
		return 0, fmt.Errorf("nil tx index")
	}
	if !x.EmbedTx {
		return 0, nil
	}
	if raw == nil {
		return 0, fmt.Errorf("nil raw block store")
	}
	if maxFiles <= 0 {
		return 0, nil
	}
	x.db.statsMu.Lock()
	x.db.loadTxStatsLocked()
	legacy := x.db.txLegacy
	x.db.statsMu.Unlock()
	if legacy <= 0 {
		return 0, nil
	}
	lower := append([]byte(nil), txKeyPrefix...)
	if cur, ok, gerr := x.db.get(indexMetaKey(txMetaUpgrade)); gerr == nil && ok && len(cur) > len(txKeyPrefix) {
		lower = cur
	}
	upper := prefixUpperBound(txKeyPrefix)
	it, err := x.db.db.NewIter(&pebble.IterOptions{LowerBound: lower, UpperBound: upper})
	if err != nil {
		return 0, err
	}
	batch := x.db.db.NewBatch()
	defer batch.Close()
	var lastKey []byte
	var dBytes int64
	scanned := 0
	for ok := it.First(); ok; ok = it.Next() {
		if upgraded >= maxFiles || scanned >= maxFiles*64 {
			break
		}
		scanned++
		lastKey = append(lastKey[:0], it.Key()...)
		v := it.Value()
		if len(v) != txIndexMetaLen {
			continue
		}
		entry, ok, uerr := upgradeLegacyEntryBytes(v, raw)
		if uerr != nil {
			_ = it.Close()
			return upgraded, uerr
		}
		if !ok {
			continue
		}
		if err := batch.Set(append([]byte(nil), it.Key()...), entry, nil); err != nil {
			_ = it.Close()
			return upgraded, err
		}
		dBytes += int64(len(entry)) - int64(len(v))
		upgraded++
	}
	exhausted := !it.Valid()
	if err := it.Close(); err != nil {
		return upgraded, err
	}
	// Cursor: resume after the last visited key; wrap to the start once the scan ends.
	if exhausted || lastKey == nil {
		_ = batch.Set(indexMetaKey(txMetaUpgrade), txKeyPrefix, nil)
	} else {
		next := append(lastKey, 0)
		_ = batch.Set(indexMetaKey(txMetaUpgrade), next, nil)
	}
	x.db.statsMu.Lock()
	defer x.db.statsMu.Unlock()
	x.db.loadTxStatsLocked()
	x.db.txLegacy -= int64(upgraded)
	x.db.txV2 += int64(upgraded)
	x.db.txBytes += dBytes
	x.db.clampTxStatsLocked()
	x.db.putTxStatsLocked(batch)
	return upgraded, batch.Commit(pebble.NoSync)
}

// upgradeLegacyEntryBytes builds a v2 entry for a 36-byte pointer using the stored block.
func upgradeLegacyEntryBytes(data []byte, raw *RawBlockStore) ([]byte, bool, error) {
	if len(data) != txIndexMetaLen {
		return nil, false, nil
	}
	hit, err := decodeTxIndexEntry(data)
	if err != nil {
		return nil, false, err
	}
	payload, err := raw.Get(hit.BlockHashLE)
	if err != nil {
		return nil, false, nil
	}
	tx, _, err := wire.ReadTxAtIndex(payload, hit.TxIndex)
	if err != nil {
		return nil, false, nil
	}
	ser, err := tx.Serialize()
	if err != nil {
		return nil, false, err
	}
	if len(ser) > 4_000_000 {
		return nil, false, fmt.Errorf("tx too large for index %d bytes", len(ser))
	}
	return encodeTxIndexEntry(hit.BlockHashLE, hit.TxIndex, ser), true, nil
}

// UpgradeLegacyTxIndexBatch upgrades legacy tx index entries under chainDir (idempotent).
func UpgradeLegacyTxIndexBatch(chainDir string, maxFiles int) (upgraded int, legacyRemaining int, err error) {
	txIx, err := OpenTxIndex(chainDir)
	if err != nil {
		return 0, 0, err
	}
	raw, err := OpenRawBlockStore(chainDir)
	if err != nil {
		return 0, 0, err
	}
	defer raw.Close()
	upgraded, err = txIx.UpgradeLegacyEntries(raw, maxFiles)
	if err != nil {
		return upgraded, 0, err
	}
	legacy, _, err := txIx.FormatStats()
	if err != nil {
		return upgraded, 0, err
	}
	return upgraded, legacy, nil
}
