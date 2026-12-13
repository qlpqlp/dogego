// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/cockroachdb/pebble"

	"dogego/pow"
)

// ReindexTxReport summarizes a full rawblocks → tx/addr index rebuild.
// The *Files fields are entry counts (the indexes are rows in indexes/db).
type ReindexTxReport struct {
	BlocksIndexed int
	TxFiles       int
	AddrRecvFiles int
	AddrSpendFiles int
	OutSpendFiles int
	Skipped       int
}

// ReindexTxFromRawBlocks rebuilds indexes/tx and indexes/addr from every *.bin under rawblocks/.
// When clearFirst is true, existing tx and address index files are removed before indexing.
// Pass live txIx/addrIx when repairing during sync so writes share the indexes/tx dir lock.
func ReindexTxFromRawBlocks(chainDir string, clearFirst bool) (ReindexTxReport, error) {
	return ReindexTxFromRawBlocksWithIndex(chainDir, clearFirst, nil, nil)
}

// ReindexTxFromRawBlocksWithIndex rebuilds indexes using optional live index handles.
func ReindexTxFromRawBlocksWithIndex(chainDir string, clearFirst bool, txIx *TxIndex, addrIx *AddrIndex) (ReindexTxReport, error) {
	return ReindexTxFromRawBlocksWithStore(chainDir, clearFirst, txIx, addrIx, nil)
}

// ReindexTxFromRawBlocksWithStore rebuilds indexes using optional live index and raw block store handles.
func ReindexTxFromRawBlocksWithStore(chainDir string, clearFirst bool, txIx *TxIndex, addrIx *AddrIndex, raw *RawBlockStore) (ReindexTxReport, error) {
	var rep ReindexTxReport
	var err error
	if txIx == nil {
		txIx, err = OpenTxIndex(chainDir)
		if err != nil {
			return rep, err
		}
	}
	if addrIx == nil {
		addrIx, err = OpenAddrIndex(chainDir)
		if err != nil {
			return rep, err
		}
	}
	if clearFirst {
		if err := ClearTxIndex(txIx); err != nil {
			return rep, err
		}
		if err := ClearAddrIndex(addrIx); err != nil {
			return rep, err
		}
	}
	if raw == nil {
		raw, err = OpenRawBlockStore(chainDir)
		if err != nil {
			return rep, err
		}
		defer raw.Close()
	}
	addrIx.SetResolver(txIx, raw)
	seen := make(map[[32]byte]bool)
	if lm := raw.ensureLocatorMem(); lm != nil {
		lm.mu.RLock()
		hashes := make([][32]byte, 0, len(lm.m))
		for h := range lm.m {
			hashes = append(hashes, h)
		}
		lm.mu.RUnlock()
		for _, id := range hashes {
			seen[id] = true
			b, err := raw.Get(id)
			if err != nil || len(b) < 80 {
				rep.Skipped++
				continue
			}
			if err := txIx.IndexBlock(id, b); err != nil {
				return rep, fmt.Errorf("index %x: %w", id[:8], err)
			}
			if err := addrIx.IndexBlock(id, b); err != nil {
				return rep, fmt.Errorf("addr index %x: %w", id[:8], err)
			}
			rep.BlocksIndexed++
		}
	}
	dir := raw.Dir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return rep, err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".bin" {
			continue
		}
		name := e.Name()
		if filepath.Ext(name) != ".bin" || len(name) != 68 {
			rep.Skipped++
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return rep, fmt.Errorf("read %s: %w", name, err)
		}
		if len(b) < 80 {
			rep.Skipped++
			continue
		}
		id := pow.BlockHashLE(b[:80])
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := txIx.IndexBlock(id, b); err != nil {
			return rep, fmt.Errorf("index %s: %w", name[:16], err)
		}
		if err := addrIx.IndexBlock(id, b); err != nil {
			return rep, fmt.Errorf("addr index %s: %w", name[:16], err)
		}
		rep.BlocksIndexed++
	}
	n, _, err := txIx.Stats()
	if err != nil {
		return rep, err
	}
	rep.TxFiles = n
	rep.AddrRecvFiles, _ = addrIx.db.countPrefix(addrRecvPrefix)
	rep.AddrSpendFiles, _ = addrIx.db.countPrefix(addrSpendPrefix)
	rep.OutSpendFiles, _ = addrIx.db.countPrefix(addrOutPrefix)
	return rep, nil
}

// ClearTxIndex drops every tx index entry (database range delete, counters and
// watermark reset) and removes legacy per-txid files under indexes/tx.
func ClearTxIndex(x *TxIndex) error {
	if x == nil {
		return fmt.Errorf("nil tx index")
	}
	if err := x.db.deletePrefix(txKeyPrefix); err != nil {
		return err
	}
	batch := x.db.db.NewBatch()
	x.db.statsMu.Lock()
	x.db.resetTxStatsLocked(batch)
	x.db.statsMu.Unlock()
	_ = batch.Delete(indexMetaKey(txMetaThrough), nil)
	_ = batch.Delete(indexMetaKey(txMetaUpgrade), nil)
	if err := batch.Commit(pebble.Sync); err != nil {
		_ = batch.Close()
		return err
	}
	_ = batch.Close()
	return removeLegacyIndexFiles(x.root)
}

// removeLegacyIndexFiles deletes every regular file directly under dir, reading the
// directory in chunks so a multi-million-entry listing never sits in memory at once.
func removeLegacyIndexFiles(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(4096)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if rmErr := os.Remove(filepath.Join(dir, e.Name())); rmErr != nil && !os.IsNotExist(rmErr) {
				return rmErr
			}
		}
		if err != nil || len(entries) == 0 {
			return nil
		}
	}
}
