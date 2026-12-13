// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"testing"

	"github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/bloom"
	"github.com/cockroachdb/pebble/vfs"
)

// indexDB is the shared Pebble database behind the tx, address and block-filter indexes.
//
// Core keeps -txindex and -blockfilterindex in LevelDB and writes one batch per block.
// DogeGo used one file per txid / per outpoint / per filter under indexes/ and filters/:
// on mainnet that is hundreds of millions of directory entries, every write was a
// create + fsync + rename, and a single NTFS directory of that size made each operation
// take seconds (live: 32 early blocks of txindex catch-up took ~3 minutes, and every
// block Put waited on the same mutex). One Pebble DB per chain directory replaces all of
// it: batched writes per block, point lookups through bloom filters, idempotent keys.
//
// Key layout (all binary, prefix byte first):
//
//	t/<txid wire 32>                         -> tx index entry (see txindex_entry.go)
//	r/<hash160 20><height BE8><txIndex BE4><vout BE4>  -> addr receive record
//	s/<hash160 20><height BE8><txIndex BE4><vin BE4>   -> addr spend record
//	o/<prev txid wire 32><prevVout BE4>      -> outpoint spend record
//	f/<block hash LE 32>                     -> filter header(32) + encoded filter
//	m/<name>                                 -> metadata counters (decimal ASCII)
type indexDB struct {
	db     *pebble.DB
	dir    string
	refs   int
	closed bool

	// Tx index counters, authoritative in memory once loaded, persisted in every
	// IndexBlock / Remove batch (m/tx/*). Shared by every TxIndex on this chain dir.
	statsMu      sync.Mutex
	statsLoaded  bool
	txCount      int64
	txBytes      int64
	txLegacy     int64
	txV2         int64
	filterCount  int64
	filterLoaded bool
}

func (h *indexDB) loadTxStatsLocked() {
	if h.statsLoaded {
		return
	}
	h.txCount, _ = h.metaInt(txMetaCount)
	h.txBytes, _ = h.metaInt(txMetaBytes)
	h.txLegacy, _ = h.metaInt(txMetaLegacy)
	h.txV2, _ = h.metaInt(txMetaV2)
	h.statsLoaded = true
}

func (h *indexDB) clampTxStatsLocked() {
	if h.txCount < 0 {
		h.txCount = 0
	}
	if h.txBytes < 0 {
		h.txBytes = 0
	}
	if h.txLegacy < 0 {
		h.txLegacy = 0
	}
	if h.txV2 < 0 {
		h.txV2 = 0
	}
}

func (h *indexDB) putTxStatsLocked(b *pebble.Batch) {
	_ = b.Set(indexMetaKey(txMetaCount), []byte(strconv.FormatInt(h.txCount, 10)), nil)
	_ = b.Set(indexMetaKey(txMetaBytes), []byte(strconv.FormatInt(h.txBytes, 10)), nil)
	_ = b.Set(indexMetaKey(txMetaLegacy), []byte(strconv.FormatInt(h.txLegacy, 10)), nil)
	_ = b.Set(indexMetaKey(txMetaV2), []byte(strconv.FormatInt(h.txV2, 10)), nil)
}

func (h *indexDB) resetTxStatsLocked(b *pebble.Batch) {
	h.txCount, h.txBytes, h.txLegacy, h.txV2 = 0, 0, 0, 0
	h.statsLoaded = true
	h.putTxStatsLocked(b)
}

var (
	indexDBMu   sync.Mutex
	indexDBOpen = map[string]*indexDB{}
)

const (
	indexDBMemTableBytes = 64 << 20
	indexDBCacheBytes    = 64 << 20
)

// IndexDBDir returns the shared index database directory under a chain data dir.
func IndexDBDir(chainDataDir string) string {
	return filepath.Join(chainDataDir, "indexes", "db")
}

// openIndexDB returns the process-wide handle for chainDataDir, opening it on first use.
// Pebble holds an exclusive lock per directory, so every TxIndex / AddrIndex /
// BlockFilterIndex for the same chain shares one handle.
func openIndexDB(chainDataDir string) (*indexDB, error) {
	dir := filepath.Clean(IndexDBDir(chainDataDir))
	indexDBMu.Lock()
	defer indexDBMu.Unlock()
	if h, ok := indexDBOpen[dir]; ok {
		h.refs++
		if !h.closed {
			return h, nil
		}
		// Reopen in place so index handles created before CloseIndexDBs (tests that run
		// the node twice in one process) see the live database again.
		pdb, err := openIndexPebble(dir)
		if err != nil {
			return nil, err
		}
		h.db = pdb
		h.closed = false
		h.statsLoaded = false
		h.filterLoaded = false
		return h, nil
	}
	pdb, err := openIndexPebble(dir)
	if err != nil {
		return nil, err
	}
	h := &indexDB{db: pdb, dir: dir, refs: 1}
	indexDBOpen[dir] = h
	return h, nil
}

func openIndexPebble(dir string) (*pebble.DB, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	cache := pebble.NewCache(indexDBCacheBytes)
	defer cache.Unref()
	opts := &pebble.Options{
		FS:                          pebbleFS(),
		Logger:                      noopPebbleLogger{},
		Cache:                       cache,
		MemTableSize:                indexDBMemTableBytes,
		MemTableStopWritesThreshold: 4,
		L0CompactionThreshold:       4,
		MaxOpenFiles:                256,
		BytesPerSync:                pebbleBytesPerSync(),
	}
	// Tests share one process and t.TempDir cannot remove a locked Pebble dir on
	// Windows. An in-memory FS keeps the API identical without leftover LOCK files.
	if testing.Testing() {
		opts.FS = vfs.NewMem()
		opts.Cache = nil
	}
	opts.Levels = make([]pebble.LevelOptions, 7)
	for i := range opts.Levels {
		opts.Levels[i].FilterPolicy = bloom.FilterPolicy(10)
		opts.Levels[i].Compression = pebble.SnappyCompression
		if i > 0 {
			opts.Levels[i].TargetFileSize = opts.Levels[i-1].TargetFileSize * 2
		} else {
			opts.Levels[i].TargetFileSize = 32 << 20
		}
	}
	pdb, err := pebble.Open(dir, opts)
	if err != nil {
		return nil, fmt.Errorf("index db open: %w", err)
	}
	return pdb, nil
}

func (h *indexDB) release() error {
	if h == nil {
		return nil
	}
	indexDBMu.Lock()
	defer indexDBMu.Unlock()
	if h.refs > 0 {
		h.refs--
	}
	if h.refs > 0 || h.closed {
		return nil
	}
	h.closed = true
	delete(indexDBOpen, h.dir)
	return h.db.Close()
}

// CloseIndexDBs makes every shared index database durable at shutdown.
//
// Outside tests the Pebble handle is flushed but left open: the dashboard feed,
// RPC and wallet hold *TxIndex values and keep reading for a few seconds after
// the shutdown defers run. A read on a closed Pebble DB panics ("pebble: closed"),
// which killed the process before the chainstate flush (live: 2026-11-06 03:54).
// The process exits right after; the OS releases the files.
func CloseIndexDBs() error {
	indexDBMu.Lock()
	defer indexDBMu.Unlock()
	var first error
	for _, h := range indexDBOpen {
		if h.closed {
			continue
		}
		var err error
		if testing.Testing() {
			err = h.db.Close()
			h.closed = true
		} else {
			err = h.db.Flush()
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

// FlushIndexDBs persists memtables of every open index database (periodic durability point).
func FlushIndexDBs() {
	indexDBMu.Lock()
	handles := make([]*indexDB, 0, len(indexDBOpen))
	for _, h := range indexDBOpen {
		if !h.closed {
			handles = append(handles, h)
		}
	}
	indexDBMu.Unlock()
	for _, h := range handles {
		_ = h.db.Flush()
	}
}

func (h *indexDB) get(key []byte) ([]byte, bool, error) {
	v, closer, err := h.db.Get(key)
	if errors.Is(err, pebble.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	out := append([]byte(nil), v...)
	_ = closer.Close()
	return out, true, nil
}

func (h *indexDB) has(key []byte) bool {
	_, closer, err := h.db.Get(key)
	if err != nil {
		return false
	}
	_ = closer.Close()
	return true
}

func (h *indexDB) metaInt(name string) (int64, bool) {
	v, ok, err := h.get(indexMetaKey(name))
	if err != nil || !ok {
		return 0, false
	}
	n, perr := strconv.ParseInt(string(v), 10, 64)
	if perr != nil {
		return 0, false
	}
	return n, true
}

func (h *indexDB) setMetaInt(name string, n int64) error {
	return h.db.Set(indexMetaKey(name), []byte(strconv.FormatInt(n, 10)), pebble.NoSync)
}

// clampMetaInt lowers a stored integer to at most h (no-op when absent or already lower).
func (h *indexDB) clampMetaInt(name string, limit int64) {
	if cur, ok := h.metaInt(name); ok && cur > limit {
		_ = h.setMetaInt(name, limit)
	}
}

func indexMetaKey(name string) []byte { return []byte("m/" + name) }

// prefixUpperBound returns the smallest key greater than every key with prefix p.
func prefixUpperBound(p []byte) []byte {
	out := append([]byte(nil), p...)
	for i := len(out) - 1; i >= 0; i-- {
		if out[i] < 0xff {
			out[i]++
			return out[:i+1]
		}
	}
	return nil
}

// hasPrefix reports whether at least one key starts with p.
func (h *indexDB) hasPrefix(p []byte) bool {
	it, err := h.db.NewIter(&pebble.IterOptions{LowerBound: p, UpperBound: prefixUpperBound(p)})
	if err != nil {
		return false
	}
	defer it.Close()
	return it.First()
}

// countPrefix counts keys starting with p (bounded prefix scan).
func (h *indexDB) countPrefix(p []byte) (int, error) {
	it, err := h.db.NewIter(&pebble.IterOptions{LowerBound: p, UpperBound: prefixUpperBound(p)})
	if err != nil {
		return 0, err
	}
	defer it.Close()
	n := 0
	for ok := it.First(); ok; ok = it.Next() {
		n++
	}
	return n, it.Error()
}

func (h *indexDB) deletePrefix(p []byte) error {
	up := prefixUpperBound(p)
	if up == nil {
		return fmt.Errorf("index db: cannot bound prefix %x", p)
	}
	return h.db.DeleteRange(p, up, pebble.Sync)
}

// DiskUsage returns the approximate on-disk size of the shared index database.
func (h *indexDB) diskUsage() int64 {
	if h == nil || h.db == nil {
		return 0
	}
	return int64(h.db.Metrics().DiskSpaceUsage())
}

func putBE32(b []byte, v uint32) { binary.BigEndian.PutUint32(b, v) }
func putBE64(b []byte, v uint64) { binary.BigEndian.PutUint64(b, v) }
