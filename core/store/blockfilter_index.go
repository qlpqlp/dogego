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
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble"
)

// BlockFilterIndex stores BIP158 basic filters in the shared Pebble index database
// (key f/<block hash LE>, value = 32-byte filter header + encoded filter). Legacy
// one-file-per-block entries under <chain>/filters/basic/ are read on a miss.
type BlockFilterIndex struct {
	dir string // legacy directory (read-only fallback); Dir() keeps returning it
	db  *indexDB
	mu  sync.Mutex
	// repairFrom is where a skip-existing repair pass resumes on this handle.
	// Remove clears it; a changed header below it (reorg) is caught by its hash.
	repairFrom atomic.Pointer[filterRepairCursor]
}

type filterRepairCursor struct {
	next     int64
	prevHash [32]byte // header hash at next-1
}

const (
	filterMetaCount   = "filter/count"
	filterMetaThrough = "filter/through"
)

var filterKeyPrefix = []byte("f/")

func filterKey(hashLE [32]byte) []byte {
	k := make([]byte, 0, 2+32)
	k = append(k, filterKeyPrefix...)
	return append(k, hashLE[:]...)
}

// OpenBlockFilterIndex opens the filter index for <chainDataDir>.
func OpenBlockFilterIndex(chainDataDir string) (*BlockFilterIndex, error) {
	d := filepath.Join(chainDataDir, "filters", "basic")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	db, err := openIndexDB(chainDataDir)
	if err != nil {
		return nil, err
	}
	return &BlockFilterIndex{dir: d, db: db}, nil
}

func (f *BlockFilterIndex) pathFor(hashLE [32]byte) string {
	return filepath.Join(f.dir, hex.EncodeToString(hashLE[:])+".dat")
}

// Put stores encoded filter bytes and the 32-byte filter header.
func (f *BlockFilterIndex) Put(hashLE [32]byte, encoded, header []byte) error {
	if f == nil {
		return nil
	}
	if len(header) != 32 {
		return fmt.Errorf("filter header must be 32 bytes")
	}
	payload := make([]byte, 32+len(encoded))
	copy(payload[:32], header)
	copy(payload[32:], encoded)
	if stallAfterBlockFilterPutTmpWrite > 0 {
		time.Sleep(stallAfterBlockFilterPutTmpWrite)
	}
	key := filterKey(hashLE)
	f.db.statsMu.Lock()
	defer f.db.statsMu.Unlock()
	f.loadCountLocked()
	batch := f.db.db.NewBatch()
	defer batch.Close()
	if !f.db.has(key) {
		f.db.filterCount++
		_ = batch.Set(indexMetaKey(filterMetaCount), []byte(fmt.Sprint(f.db.filterCount)), nil)
	}
	if err := batch.Set(key, payload, nil); err != nil {
		return err
	}
	return batch.Commit(pebble.NoSync)
}

func (f *BlockFilterIndex) loadCountLocked() {
	if f.db.filterLoaded {
		return
	}
	f.db.filterCount, _ = f.db.metaInt(filterMetaCount)
	f.db.filterLoaded = true
}

// Get loads a stored filter and header (database first, legacy file on a miss).
func (f *BlockFilterIndex) Get(hashLE [32]byte) (encoded, header []byte, err error) {
	if f == nil {
		return nil, nil, fmt.Errorf("filter index disabled")
	}
	b, ok, err := f.db.get(filterKey(hashLE))
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		b, err = os.ReadFile(f.pathFor(hashLE))
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil, fmt.Errorf("filter not found")
			}
			return nil, nil, err
		}
	}
	if len(b) < 32 {
		return nil, nil, fmt.Errorf("corrupt filter entry")
	}
	hdr := make([]byte, 32)
	copy(hdr, b[:32])
	return append([]byte(nil), b[32:]...), hdr, nil
}

// Has reports whether a filter exists for this block.
func (f *BlockFilterIndex) Has(hashLE [32]byte) bool {
	if f == nil {
		return false
	}
	if f.HasIndexed(hashLE) {
		return true
	}
	_, err := os.Stat(f.pathFor(hashLE))
	return err == nil
}

// HasIndexed reports a filter stored in the index database.
// It does not Stat the legacy one-file-per-block directory. That directory can
// hold millions of files, and a miss there is too slow for getblockchaininfo.
func (f *BlockFilterIndex) HasIndexed(hashLE [32]byte) bool {
	if f == nil || f.db == nil {
		return false
	}
	return f.db.has(filterKey(hashLE))
}

// Dir returns the legacy filters/basic directory path.
func (f *BlockFilterIndex) Dir() string {
	if f == nil {
		return ""
	}
	return f.dir
}

// Count returns the number of stored filters (database counter; instant).
func (f *BlockFilterIndex) Count() (int, error) {
	if f == nil {
		return 0, nil
	}
	f.db.statsMu.Lock()
	defer f.db.statsMu.Unlock()
	f.loadCountLocked()
	return int(f.db.filterCount), nil
}

// Remove deletes a stored filter (no error if absent).
func (f *BlockFilterIndex) Remove(hashLE [32]byte) error {
	if f == nil {
		return nil
	}
	f.repairFrom.Store(nil)
	key := filterKey(hashLE)
	f.db.statsMu.Lock()
	defer f.db.statsMu.Unlock()
	f.loadCountLocked()
	if f.db.has(key) {
		batch := f.db.db.NewBatch()
		defer batch.Close()
		_ = batch.Delete(key, nil)
		if f.db.filterCount > 0 {
			f.db.filterCount--
		}
		_ = batch.Set(indexMetaKey(filterMetaCount), []byte(fmt.Sprint(f.db.filterCount)), nil)
		if err := batch.Commit(pebble.NoSync); err != nil {
			return err
		}
	}
	err := os.Remove(f.pathFor(hashLE))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// IndexedThrough returns the catch-up watermark (highest height with filters contiguous
// from genesis), or -1 when unknown. Persisted so restarts resume instead of rebuilding.
func (f *BlockFilterIndex) IndexedThrough() int64 {
	if f == nil {
		return -1
	}
	n, ok := f.db.metaInt(filterMetaThrough)
	if !ok {
		return -1
	}
	return n
}

// SetIndexedThrough persists the catch-up watermark.
func (f *BlockFilterIndex) SetIndexedThrough(h int64) error {
	if f == nil {
		return nil
	}
	if h < -1 {
		h = -1
	}
	return f.db.setMetaInt(filterMetaThrough, h)
}

// Close releases this handle's reference on the shared index database.
func (f *BlockFilterIndex) Close() error {
	if f == nil || f.db == nil {
		return nil
	}
	return f.db.release()
}

// ClampIndexedThrough lowers the watermark after blocks above h were removed.
func (f *BlockFilterIndex) ClampIndexedThrough(h int64) {
	if f == nil {
		return
	}
	if cur := f.IndexedThrough(); cur > h {
		_ = f.SetIndexedThrough(h)
	}
}
