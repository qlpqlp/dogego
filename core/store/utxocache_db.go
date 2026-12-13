// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"dogego/applog"

	"github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/bloom"
)

// Disk-backed chainstate (Core CCoinsViewDB + CCoinsViewCache model).
//
// The coin map in UtxoCache is only the *working set*: coins touched since the last
// flush (dirty) plus coins read from disk for validation (clean). Everything else lives
// in a Pebble database under <chainRoot>/chainstate. When the working set grows past
// the dbcache budget it is flushed to Pebble and dropped, so process RAM stays bounded
// no matter how large the real UTXO set is. All data written here is validated chain
// state produced by ConnectBlock from real stored bodies.

const (
	// UtxoChainstateDirName is the Pebble directory under the chain data dir.
	UtxoChainstateDirName = "chainstate"
	// utxoChainstateTipFile is a tiny sidecar mirroring the flushed tip/count so
	// startup heuristics can read them without opening Pebble (which holds a lock).
	utxoChainstateTipFile = "tip.json"

	utxoDBSchemaVersion = 1

	// utxoDBBatchBytes bounds one Pebble batch during a flush. A flush that spans
	// several batches is bracketed by a pending-range marker (Core DB_HEAD_BLOCKS).
	utxoDBBatchBytes = 48 << 20
	// utxoDBMemTableBytes is Pebble's write buffer. Kept modest: it is RAM too.
	utxoDBMemTableBytes = 32 << 20
	// utxoDBMinBlockCache / utxoDBMaxBlockCache bound Pebble's block cache, carved
	// out of the total dbcache budget (shared with the coins map).
	utxoDBMinBlockCache = 16 << 20
	utxoDBMaxBlockCache = 512 << 20
	// utxoDBFlushScratchBytes reserves headroom for one Pebble batch while flushing.
	utxoDBFlushScratchBytes = 48 << 20
)

// BulkReplayFlushMaxAge bounds how much deep-connect work sits only in RAM.
var BulkReplayFlushMaxAge = 15 * time.Minute

var (
	utxoKeyCoinPrefix = byte('c')
	utxoKeyMetaPrefix = byte('m')
	utxoMetaSchema    = []byte("mschema")
	utxoMetaTip       = []byte("mtip")
	utxoMetaCount     = []byte("mcount")
	utxoMetaPending   = []byte("mpending") // flush in progress: from,to
	utxoCoinLower     = []byte{utxoKeyCoinPrefix}
	utxoCoinUpper     = []byte{utxoKeyCoinPrefix + 1}
)

type noopPebbleLogger struct{}

func (noopPebbleLogger) Infof(string, ...interface{})  {}
func (noopPebbleLogger) Errorf(string, ...interface{}) {}
func (noopPebbleLogger) Fatalf(string, ...interface{}) {}

// utxoDB wraps the Pebble chainstate handle plus its flushed metadata.
type utxoDB struct {
	db    *pebble.DB
	cache *pebble.Cache
	dir   string
	// tip is the height whose state is fully on disk (-1 = empty).
	tip int64
	// count is the number of unspent coins on disk at tip.
	count int64
	// pendingFrom/pendingTo (>= 0) mean a multi-batch flush was interrupted: disk
	// state is somewhere between tip=pendingFrom and pendingTo and must be replayed.
	pendingFrom, pendingTo int64
}

// UtxoChainstateDir returns the Pebble chainstate directory under a chain data dir.
func UtxoChainstateDir(chainRoot string) string {
	return filepath.Join(chainRoot, UtxoChainstateDirName)
}

func utxoCoinKey(k [36]byte) []byte {
	b := make([]byte, 37)
	b[0] = utxoKeyCoinPrefix
	copy(b[1:], k[:])
	return b
}

// encodeUtxoCoinValue: value(8 LE) | height(4 LE) | flags(1: bit0 coinbase) | script.
func encodeUtxoCoinValue(dst []byte, value int64, height int32, coinbase bool, pk []byte) []byte {
	dst = dst[:0]
	var fixed [13]byte
	binary.LittleEndian.PutUint64(fixed[0:8], uint64(value))
	binary.LittleEndian.PutUint32(fixed[8:12], uint32(height))
	if coinbase {
		fixed[12] = 1
	}
	dst = append(dst, fixed[:]...)
	return append(dst, pk...)
}

func decodeUtxoCoinValue(v []byte) (UtxoEntry, bool) {
	e, ok := decodeUtxoCoinMeta(v)
	if !ok {
		return UtxoEntry{}, false
	}
	e.PkScript = append([]byte(nil), v[13:]...)
	return e, true
}

// decodeUtxoCoinMeta reads value, height, and the coinbase flag and leaves the
// script behind. Assumevalid connect only needs those fields; copying every
// script into the prefetch map was pure allocation.
func decodeUtxoCoinMeta(v []byte) (UtxoEntry, bool) {
	if len(v) < 13 {
		return UtxoEntry{}, false
	}
	return UtxoEntry{
		Value:    int64(binary.LittleEndian.Uint64(v[0:8])),
		Height:   int64(int32(binary.LittleEndian.Uint32(v[8:12]))),
		Coinbase: v[12]&1 != 0,
	}, true
}

func utxoBlockCacheBytes(totalBudget int64) int64 {
	// Random chainstate lookups need a sstable cache in RAM. Take a quarter of
	// the total -dbcache figure; utxoCoinsBudgetBytes subtracts this so the coin
	// map and Pebble do not both claim the same megabytes (live: 2260+1024 under
	// a 4096 process_ram_mb ceiling collapsed connect into GC). Prevout reads at
	// the tip are random over a 12 GB set: a 960 MiB cache hit 5-30% and was the
	// largest single heap holder that kept an 8 GB host pinned at hard pressure.
	c := totalBudget / 4
	if c < utxoDBMinBlockCache {
		c = utxoDBMinBlockCache
	}
	if c > utxoDBMaxBlockCache {
		c = utxoDBMaxBlockCache
	}
	return c
}

// utxoCoinsBudgetBytes is the Go coin-map share of total -dbcache after Pebble's
// block cache, memtables, and one flush batch are reserved. Tiny budgets (unit
// tests) keep the whole figure for the map.
func utxoCoinsBudgetBytes(totalBudget int64) int64 {
	if totalBudget <= 0 {
		return totalBudget
	}
	if totalBudget < 64<<20 {
		return totalBudget
	}
	pebble := utxoBlockCacheBytes(totalBudget)
	overhead := int64(utxoDBMemTableBytes)*2 + utxoDBFlushScratchBytes
	coins := totalBudget - pebble - overhead
	if coins < 256<<20 {
		coins = totalBudget / 2
	}
	if coins < 64<<20 {
		coins = 64 << 20
	}
	if coins > totalBudget {
		coins = totalBudget
	}
	return coins
}

func openUtxoDB(dir string, budget int64) (*utxoDB, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	cache := pebble.NewCache(utxoBlockCacheBytes(budget))
	opts := &pebble.Options{
		FS:           pebbleFS(),
		Logger:       noopPebbleLogger{},
		Cache:        cache,
		MemTableSize: utxoDBMemTableBytes,
		// Two memtables in flight at most; the flush path writes big sequential batches.
		MemTableStopWritesThreshold: 3,
		L0CompactionThreshold:       4,
		MaxOpenFiles:                512,
		BytesPerSync:                pebbleBytesPerSync(),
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
		cache.Unref()
		return nil, fmt.Errorf("chainstate open: %w", err)
	}
	d := &utxoDB{db: pdb, cache: cache, dir: dir, tip: -1, pendingFrom: -1, pendingTo: -1}
	if err := d.loadMeta(); err != nil {
		_ = pdb.Close()
		cache.Unref()
		return nil, err
	}
	return d, nil
}

func (d *utxoDB) metaInt(key []byte) (int64, bool, error) {
	v, closer, err := d.db.Get(key)
	if errors.Is(err, pebble.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer closer.Close()
	n, perr := strconv.ParseInt(string(v), 10, 64)
	if perr != nil {
		return 0, false, fmt.Errorf("chainstate meta %q: %w", key, perr)
	}
	return n, true, nil
}

func (d *utxoDB) loadMeta() error {
	ver, ok, err := d.metaInt(utxoMetaSchema)
	if err != nil {
		return err
	}
	if !ok {
		if err := d.db.Set(utxoMetaSchema, []byte(strconv.Itoa(utxoDBSchemaVersion)), pebble.Sync); err != nil {
			return err
		}
	} else if ver != utxoDBSchemaVersion {
		return fmt.Errorf("chainstate: unsupported schema %d", ver)
	}
	if tip, ok, err := d.metaInt(utxoMetaTip); err != nil {
		return err
	} else if ok {
		d.tip = tip
	}
	if n, ok, err := d.metaInt(utxoMetaCount); err != nil {
		return err
	} else if ok {
		d.count = n
	}
	v, closer, err := d.db.Get(utxoMetaPending)
	if err == nil {
		var pr struct{ From, To int64 }
		if jerr := json.Unmarshal(v, &pr); jerr == nil {
			d.pendingFrom, d.pendingTo = pr.From, pr.To
		}
		closer.Close()
	} else if !errors.Is(err, pebble.ErrNotFound) {
		return err
	}
	if d.pendingTo < 0 {
		// Undo without a pending marker is an orphan (flush committed, or crash
		// before the marker). Never apply it: the chainstate is already consistent.
		removeFlushUndo(d.dir)
	}
	return nil
}

func (d *utxoDB) get(k [36]byte) (UtxoEntry, bool, error) {
	var kb [37]byte
	kb[0] = utxoKeyCoinPrefix
	copy(kb[1:], k[:])
	t0 := time.Now()
	v, closer, err := d.db.Get(kb[:])
	utxoReadStats.dbGets.Add(1)
	utxoReadStats.dbNanos.Add(int64(time.Since(t0)))
	if errors.Is(err, pebble.ErrNotFound) {
		return UtxoEntry{}, false, nil
	}
	if err != nil {
		return UtxoEntry{}, false, err
	}
	e, ok := decodeUtxoCoinValue(v)
	closer.Close()
	if !ok {
		return UtxoEntry{}, false, fmt.Errorf("chainstate: corrupt coin record")
	}
	return e, true, nil
}

// getMeta is get without copying the script bytes out of the Pebble value.
func (d *utxoDB) getMeta(k [36]byte) (UtxoEntry, bool, error) {
	var kb [37]byte
	kb[0] = utxoKeyCoinPrefix
	copy(kb[1:], k[:])
	v, closer, err := d.db.Get(kb[:])
	if errors.Is(err, pebble.ErrNotFound) {
		return UtxoEntry{}, false, nil
	}
	if err != nil {
		return UtxoEntry{}, false, err
	}
	e, ok := decodeUtxoCoinMeta(v)
	closer.Close()
	if !ok {
		return UtxoEntry{}, false, fmt.Errorf("chainstate: corrupt coin record")
	}
	return e, true, nil
}

func (d *utxoDB) writeTipSidecar() {
	b, err := json.Marshal(struct {
		Tip     int64 `json:"tip"`
		Count   int64 `json:"count"`
		Updated int64 `json:"updated_unix"`
	}{d.tip, d.count, time.Now().Unix()})
	if err != nil {
		return
	}
	p := filepath.Join(d.dir, utxoChainstateTipFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

// readUtxoChainstateSidecar returns the flushed tip/count recorded next to the Pebble
// files. ok is false when no chainstate exists.
func readUtxoChainstateSidecar(chainRoot string) (tip int64, count int64, modUnix int64, ok bool) {
	p := filepath.Join(UtxoChainstateDir(chainRoot), utxoChainstateTipFile)
	b, err := os.ReadFile(p)
	if err != nil {
		return -1, 0, 0, false
	}
	var v struct {
		Tip     int64 `json:"tip"`
		Count   int64 `json:"count"`
		Updated int64 `json:"updated_unix"`
	}
	if json.Unmarshal(b, &v) != nil {
		return -1, 0, 0, false
	}
	return v.Tip, v.Count, v.Updated, true
}

func (d *utxoDB) close() error {
	if d == nil || d.db == nil {
		return nil
	}
	err := d.db.Close()
	d.db = nil
	if d.cache != nil {
		d.cache.Unref()
		d.cache = nil
	}
	return err
}

// wipe drops every coin and resets the tip (header reorg / rebuild from genesis).
func (d *utxoDB) wipe() error {
	b := d.db.NewBatch()
	defer b.Close()
	if err := b.DeleteRange(utxoCoinLower, utxoCoinUpper, nil); err != nil {
		return err
	}
	if err := b.Set(utxoMetaTip, []byte("-1"), nil); err != nil {
		return err
	}
	if err := b.Set(utxoMetaCount, []byte("0"), nil); err != nil {
		return err
	}
	if err := b.Delete(utxoMetaPending, nil); err != nil {
		return err
	}
	if err := b.Commit(pebble.Sync); err != nil {
		return err
	}
	d.tip, d.count = -1, 0
	d.pendingFrom, d.pendingTo = -1, -1
	d.writeTipSidecar()
	// Pre-flush images describe coins of the wiped set; rolling them back onto an
	// empty chainstate would resurrect spent outputs.
	removeFlushUndo(d.dir)
	return nil
}

// OpenUtxoCache opens (creating if needed) the disk-backed chainstate under chainRoot.
// budgetBytes is the dbcache working-set budget; 0 selects a conservative default.
// A chainstate that fails to open is moved aside (chainstate.stale.<reason>) and a
// fresh one is created, mirroring the utxo.cache quarantine behaviour.
func OpenUtxoCache(chainRoot string, budgetBytes int64) (u *UtxoCache, quarantined bool, err error) {
	if chainRoot == "" {
		return nil, false, fmt.Errorf("chainstate: empty chain root")
	}
	if budgetBytes <= 0 {
		budgetBytes = 450 << 20
	}
	dir := UtxoChainstateDir(chainRoot)
	d, err := openUtxoDB(dir, budgetBytes)
	if err != nil {
		if _, serr := os.Stat(dir); serr != nil {
			return nil, false, err
		}
		stale := dir + ".stale.corrupt"
		if _, serr := os.Stat(stale); serr == nil {
			stale = dir + ".stale." + strconv.FormatInt(time.Now().Unix(), 10)
		}
		if rerr := os.Rename(dir, stale); rerr != nil {
			return nil, false, fmt.Errorf("%v (and could not quarantine: %v)", err, rerr)
		}
		d, err = openUtxoDB(dir, budgetBytes)
		if err != nil {
			return nil, true, err
		}
		quarantined = true
	}
	u = &UtxoCache{
		tipHeight: d.tip,
		coins:     make(map[[36]byte]utxoCoin),
		db:        d,
		budget:    utxoCoinsBudgetBytes(budgetBytes),
		count:     d.count,
	}
	if d.pendingFrom >= 0 || d.pendingTo >= 0 {
		// Interrupted flush: disk holds a mix of pendingFrom and pendingTo state.
		u.tipHeight = d.pendingFrom
	}
	u.publishLocked()
	return u, quarantined, nil
}

// DiskBacked reports whether coins spill to the Pebble chainstate (false for the
// pure in-memory cache used by unit tests and NewUtxoCache).
func (u *UtxoCache) DiskBacked() bool {
	if u == nil {
		return false
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.db != nil
}

// PebbleBlockCacheBytes is the chainstate block cache currently in RAM.
// Zero when this cache is not disk-backed.
func (u *UtxoCache) PebbleBlockCacheBytes() int64 {
	if u == nil {
		return 0
	}
	u.mu.RLock()
	d := u.db
	u.mu.RUnlock()
	if d == nil || d.db == nil {
		return 0
	}
	return int64(d.db.Metrics().BlockCache.Size)
}

// SetBudgetBytes updates the total -dbcache figure. The coin map is clamped to
// the share left after Pebble's caches (mempressure may lower it). When the new
// budget is below the current working set, clean coins are trimmed and dirty
// coins are flushed so live heap can fall with the governor.
func (u *UtxoCache) SetBudgetBytes(b int64) {
	if u == nil {
		return
	}
	u.lock()
	defer u.unlock()
	u.budget = utxoCoinsBudgetBytes(b)
	// Deep connect holds the working set on purpose. Enforcing here is what the
	// soft RAM governor did every few seconds: shrink the budget, flush, and
	// turn a warm cache into a per-block Pebble write. Hard pressure still
	// calls Flush.
	if u.bulkReplay > 0 {
		return
	}
	_ = u.enforceBudgetLocked()
}

// TrimCleanWorkingSet drops clean read-through coins until the estimate is under
// 3/4 of the budget. Soft mempressure uses this so RPC is not blocked on a full
// flush; dirty outputs stay for the next ConnectBlock.
func (u *UtxoCache) TrimCleanWorkingSet() {
	if u == nil {
		return
	}
	u.lock()
	defer u.unlock()
	if u.db == nil || u.budget <= 0 || u.bulkReplay > 0 {
		return
	}
	before := len(u.coins)
	u.trimToBudgetLocked()
	if len(u.coins) < before {
		u.rebuildCoinsMapLocked()
	}
}

// WorkingSetCoins returns the number of coins currently held in the Go map
// (dirty, clean, and spent tombstones).
func (u *UtxoCache) WorkingSetCoins() int {
	if u == nil {
		return 0
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return len(u.coins)
}

// BudgetBytes returns the dbcache working-set budget (0 = unbounded in-memory cache).
func (u *UtxoCache) BudgetBytes() int64 {
	if u == nil {
		return 0
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.budget
}

// FlushedTipHeight is the height whose chainstate is durable on disk (-1 when the
// cache is in-memory only or empty).
func (u *UtxoCache) FlushedTipHeight() int64 {
	if u == nil {
		return -1
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	if u.db == nil {
		return -1
	}
	return u.db.tip
}

// PendingReplayRange reports an interrupted multi-batch flush: disk state is a mix of
// heights from and to, and blocks (from, to] must be re-applied (ReplayPendingRange)
// before validated ConnectBlock may resume.
func (u *UtxoCache) PendingReplayRange() (from, to int64, ok bool) {
	if u == nil {
		return -1, -1, false
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	if u.db == nil || u.db.pendingTo < 0 {
		return -1, -1, false
	}
	return u.db.pendingFrom, u.db.pendingTo, true
}

// ReplayPendingRange re-applies the stored bodies of an interrupted flush range. The
// bodies were already validated when first connected; re-applying coin deltas is
// idempotent, so the DB ends in the exact state of height to. The result is flushed
// and the coin count recomputed from disk.
func (u *UtxoCache) ReplayPendingRange(j *HeaderJournal, raw *RawBlockStore) error {
	from, to, ok := u.PendingReplayRange()
	if !ok {
		return nil
	}
	if j == nil || raw == nil {
		return fmt.Errorf("chainstate replay: missing stores")
	}
	if err := u.applyRange(j, raw, from+1, to); err != nil {
		return err
	}
	u.lock()
	defer u.unlock()
	// The working set now holds the full (from, to] delta. flushLocked refuses to
	// run over a pending range; it re-commits the same marker on disk and clears
	// it with the new tip, so dropping the in-memory copy here is safe.
	u.db.pendingFrom, u.db.pendingTo = -1, -1
	if err := u.flushLocked(); err != nil {
		return err
	}
	return u.recountLocked()
}

// recountLocked recomputes the on-disk coin count by scanning Pebble (recovery only).
func (u *UtxoCache) recountLocked() error {
	if u.db == nil {
		return nil
	}
	it, err := u.db.db.NewIter(&pebble.IterOptions{LowerBound: utxoCoinLower, UpperBound: utxoCoinUpper})
	if err != nil {
		return err
	}
	var n int64
	for it.First(); it.Valid(); it.Next() {
		n++
		if n&0xfffff == 0 {
			SetBootStatus(BootStatus{Stage: "utxo", File: UtxoChainstateDirName, ItemsDone: uint64(n),
				Detail: fmt.Sprintf("Verifying chainstate · %d outputs", n)})
		}
	}
	if err := it.Close(); err != nil {
		return err
	}
	u.db.count = n
	u.count = n
	if err := u.db.db.Set(utxoMetaCount, []byte(strconv.FormatInt(n, 10)), pebble.Sync); err != nil {
		return err
	}
	u.db.writeTipSidecar()
	return nil
}

// Flush writes every dirty coin to the chainstate and drops the working set (Core
// FlushStateToDisk). No-op for in-memory caches.
func (u *UtxoCache) Flush() error {
	if u == nil {
		return nil
	}
	u.lock()
	defer u.unlock()
	return u.flushLocked()
}

// Close flushes and releases the Pebble handle. The cache is unusable afterwards.
func (u *UtxoCache) Close() error {
	if u == nil {
		return nil
	}
	u.lock()
	defer u.unlock()
	if u.db == nil {
		return nil
	}
	ferr := u.flushLocked()
	cerr := u.db.close()
	u.db = nil
	if ferr != nil {
		return ferr
	}
	return cerr
}

// overBudgetLocked reports whether the working set exceeds the dbcache budget.
func (u *UtxoCache) overBudgetLocked() bool {
	if u.db == nil || u.budget <= 0 {
		return false
	}
	return u.approxMemoryBytesLocked() >= u.budget
}

// maybeFlushLocked flushes when the working set is over budget (called after each block).
// Clean read-through coins (historical inputs pulled in for validation) are dropped
// first. Flushing used to wipe the whole map, including outputs this catch-up just
// created, so the next blocks re-read those spends from Pebble.
func (u *UtxoCache) maybeFlushLocked() error {
	if u.bulkReplay > 0 {
		// Soft rewind / rebuild: keep I/O on applying bodies. Do not trimClean every
		// block when over budget (that made an 8k window crawl for tens of minutes).
		// Spill only on a coarse height cadence; EndBulkReplay always Sync-flushes.
		every := u.bulkReplayFlushEvery
		if every <= 0 {
			every = 262144
		}
		if every > 0 && u.tipHeight > 0 && u.tipHeight%every == 0 {
			return u.flushLocked()
		}
		// Deep connect holds bulk mode for hours. Without an age bound the only
		// commits were dbcache-full ones (1-2 h apart), and any stop or Windows
		// restart threw that whole window away.
		if !u.lastFlushAt.IsZero() && time.Since(u.lastFlushAt) >= BulkReplayFlushMaxAge {
			return u.flushLocked()
		}
		return nil
	}
	return u.enforceBudgetLocked()
}

// InBulkReplay reports whether BeginBulkReplay is still held.
func (u *UtxoCache) InBulkReplay() bool {
	if u == nil {
		return false
	}
	u.lock()
	defer u.unlock()
	return u.bulkReplay > 0
}

// BeginBulkReplay suspends per-block dbcache flushes for a rewind/rebuild window.
// Pair with EndBulkReplay (which flushes). Nested calls are reference-counted.
func (u *UtxoCache) BeginBulkReplay() {
	if u == nil {
		return
	}
	u.lock()
	if u.bulkReplay == 0 && u.lastFlushAt.IsZero() {
		u.lastFlushAt = time.Now()
	}
	u.bulkReplay++
	// Default: no mid-window spill for typical soft-rewind sizes (≤262k). A mid
	// flush of a multi-million dirty set was stalling recovery for many minutes
	// while the dock still said "Recovering". EndBulkReplay flushes once.
	if u.bulkReplayFlushEvery <= 0 {
		u.bulkReplayFlushEvery = 262144
	}
	u.unlock()
}

// EndBulkReplay ends a BeginBulkReplay section and flushes when nesting returns to zero.
func (u *UtxoCache) EndBulkReplay() error {
	if u == nil {
		return nil
	}
	u.lock()
	defer u.unlock()
	if u.bulkReplay > 0 {
		u.bulkReplay--
	}
	if u.bulkReplay > 0 {
		return nil
	}
	return u.flushLocked()
}

// enforceBudgetLocked trims clean coins and flushes when the working set exceeds
// the dbcache budget or a hard coin-count ceiling. Caller holds u.mu.
func (u *UtxoCache) enforceBudgetLocked() error {
	if u.db == nil || u.budget <= 0 {
		return nil
	}
	if !u.overBudgetLocked() && !u.overCoinCeilingLocked() {
		return nil
	}
	target := u.budget * 3 / 4
	if target < 1 {
		target = u.budget
	}
	before := len(u.coins)
	u.trimCleanLocked(target)
	if !u.overBudgetLocked() && !u.overCoinCeilingLocked() {
		if len(u.coins) < before {
			u.rebuildCoinsMapLocked()
		}
		return nil
	}
	return u.flushLocked()
}

// overCoinCeilingLocked is a backstop when approxMemoryBytes under-counts: more
// coins than budget/perEntry must spill even if the byte estimate still looks fine.
func (u *UtxoCache) overCoinCeilingLocked() bool {
	if u == nil || u.db == nil || u.budget <= 0 {
		return false
	}
	per := utxoCoinMapBytesPerEntry()
	if per < 1 {
		return false
	}
	max := int(u.budget/per) + int(u.budget/per)/4 // 125% of budgeted slots
	if max < 4096 {
		max = 4096
	}
	return len(u.coins) > max
}

// trimCleanLocked drops coins that are not dirty until the estimate is at or under
// target. Dirty and fresh coins stay: they are the outputs the next blocks spend.
// Caller holds u.mu.
func (u *UtxoCache) trimCleanLocked(target int64) {
	if u == nil || u.approxMemoryBytesLocked() <= target {
		return
	}
	per := utxoCoinMapBytesPerEntry()
	cur := u.approxMemoryBytesLocked()
	for k, c := range u.coins {
		if c.dirty() || c.fresh() {
			continue
		}
		extra := int64(0)
		if c.longPk() && u.longPk != nil {
			if pk, ok := u.longPk[k]; ok {
				extra = 36 + 24 + int64(len(pk))
				delete(u.longPk, k)
			}
		}
		delete(u.coins, k)
		cur -= per + extra
		if cur <= target {
			break
		}
	}
	if len(u.longPk) == 0 {
		u.longPk = nil
	}
}

// rebuildCoinsMapLocked copies surviving coins into a tightly sized map so Go
// releases the previous table after large deletes. Caller holds u.mu.
func (u *UtxoCache) rebuildCoinsMapLocked() {
	if u == nil {
		return
	}
	n := len(u.coins)
	if n == 0 {
		u.coins = make(map[[36]byte]utxoCoin)
		return
	}
	next := make(map[[36]byte]utxoCoin, n)
	for k, c := range u.coins {
		next[k] = c
	}
	u.coins = next
}

// flushLocked is the Core FlushStateToDisk equivalent. Caller holds u.mu for writing.
//
// Crash safety: when the dirty set needs more than one Pebble batch, a pending marker
// (from, to) is committed first and removed in the final batch together with the new
// tip. If the process dies in between, OpenUtxoCache reports PendingReplayRange and
// the node re-applies the stored bodies of that range (idempotent) before resuming.
func (u *UtxoCache) flushLocked() error {
	d := u.db
	if d == nil {
		return nil
	}
	// A flush can take seconds; let lock-free readers see the new tip meanwhile.
	u.publishLocked()
	from, to := d.tip, u.tipHeight
	dirty := 0
	for _, c := range u.coins {
		if c.dirty() {
			dirty++
		}
	}
	if dirty == 0 && from == to && d.pendingTo < 0 {
		// Nothing changed. Trim only when the working set is over budget so a
		// quiet flush does not throw away coins the next blocks are about to spend.
		if u.overBudgetLocked() {
			u.trimToBudgetLocked()
			u.rebuildCoinsMapLocked()
		}
		return nil
	}
	if d.pendingTo >= 0 {
		return fmt.Errorf("chainstate flush: interrupted flush still pending (tip %d)", d.tip)
	}
	if err := chainstateFlushSpaceCheck(d.dir, dirty); err != nil {
		return err
	}
	// Undo first, then coin batches. A crash after this point rolls back to `from`
	// instead of replaying blocks onto a half-deleted UTXO set.
	if err := u.writeFlushUndoLocked(from, to); err != nil {
		return err
	}
	committed := false
	defer func() {
		if committed || d.pendingTo < 0 {
			removeFlushUndo(d.dir)
		}
	}()
	estBytes := int64(dirty) * 110
	multi := estBytes > utxoDBBatchBytes
	// A large flush used to fsync the whole WAL on the connect thread. Live
	// catch-up sat inside that commit, so chainActive did not move and no
	// stall line was logged. The pending marker below makes a crash replay
	// the same bodies. Shutdown still Syncs.
	if multi || dirty > 8192 {
		applog.Line("utxo", fmt.Sprintf("chainstate flush started through height %d (%d dirty coins)", to, dirty))
		// Re-open the bottom-dock recovering banner even after MarkBootReady so
		// operators see a long multi-batch flush instead of a silent stall.
		publishChainstateFlushProgress(0, dirty)
	}
	// Pending is set for every flush, not only multi-batch ones. Coin batches can
	// spill past the size estimate; without the marker a crash would delete the
	// undo file and leave a mixed chainstate.
	pm, _ := json.Marshal(struct{ From, To int64 }{from, to})
	if err := d.db.Set(utxoMetaPending, pm, pebble.Sync); err != nil {
		return err
	}
	d.pendingFrom, d.pendingTo = from, to
	b := d.db.NewBatch()
	val := make([]byte, 0, 64)
	var scratch [utxoInlineScript]byte
	written := 0
	for k, c := range u.coins {
		if !c.dirty() {
			continue
		}
		kb := utxoCoinKey(k)
		var err error
		if c.spent() {
			err = b.Delete(kb, nil)
		} else {
			val = encodeUtxoCoinValue(val, c.value, c.height, c.coinbase(), u.pkScriptLocked(k, &c, &scratch, false))
			err = b.Set(kb, val, nil)
		}
		if err != nil {
			b.Close()
			return err
		}
		written++
		if b.Len() >= utxoDBBatchBytes {
			if err := b.Commit(pebble.NoSync); err != nil {
				b.Close()
				return err
			}
			b.Close()
			b = d.db.NewBatch()
			publishChainstateFlushProgress(written, dirty)
		}
	}
	if err := b.Set(utxoMetaTip, []byte(strconv.FormatInt(to, 10)), nil); err != nil {
		b.Close()
		return err
	}
	if err := b.Set(utxoMetaCount, []byte(strconv.FormatInt(u.count, 10)), nil); err != nil {
		b.Close()
		return err
	}
	if err := b.Delete(utxoMetaPending, nil); err != nil {
		b.Close()
		return err
	}
	// Sync the tip clear together with the last coins. Undo is removed only after
	// this commit, so a crash still has both the marker and the undo file.
	if err := b.Commit(pebble.Sync); err != nil {
		b.Close()
		return err
	}
	b.Close()
	if multi || dirty > 8192 {
		applog.Line("utxo", fmt.Sprintf("chainstate flush committed through height %d", to))
		// Clear the recovering banner; connect catch-up / download phases take over.
		MarkBootReady()
	}
	d.tip = to
	d.count = u.count
	d.pendingFrom, d.pendingTo = -1, -1
	committed = true
	u.lastFlushAt = time.Now()
	// Coins just written are on disk. Keep them in RAM as clean entries so the
	// next blocks do not re-read every input. Clearing FRESH is required: a
	// later spend of a coin that is still marked fresh would drop it without
	// deleting the copy now stored in the chainstate.
	for k, c := range u.coins {
		if c.spent() {
			delete(u.coins, k)
			if u.longPk != nil {
				delete(u.longPk, k)
			}
			continue
		}
		if c.dirty() || c.fresh() {
			c.flags &^= utxoCoinFlagDirty | utxoCoinFlagFresh
			u.coins[k] = c
		}
	}
	if len(u.longPk) == 0 {
		u.longPk = nil
	}
	u.trimToBudgetLocked()
	// Deleting map entries does not shrink the Go map table. Rebuild so the
	// next catch-up window does not keep the previous peak allocation under
	// process_ram_mb.
	u.rebuildCoinsMapLocked()
	d.writeTipSidecar()
	return nil
}

// trimToBudgetLocked drops clean coins until the working set is under 3/4 of
// the dbcache budget. Dirty coins are left for the next flush. Caller holds u.mu.
func (u *UtxoCache) trimToBudgetLocked() {
	if u == nil || !u.overBudgetLocked() {
		return
	}
	target := u.budget * 3 / 4
	if target < 1 {
		target = u.budget
	}
	u.trimCleanLocked(target)
}

// utxoDBIter yields on-disk coins in key order. Caller must Close.
type utxoDBIter struct {
	it *pebble.Iterator
}

func (d *utxoDB) iter() (*utxoDBIter, error) {
	it, err := d.db.NewIter(&pebble.IterOptions{LowerBound: utxoCoinLower, UpperBound: utxoCoinUpper})
	if err != nil {
		return nil, err
	}
	return &utxoDBIter{it: it}, nil
}

// forEachCoinSorted visits every unspent coin in outpoint key order (txid-major).
// Disk-backed caches first flush the working set under the lock and then stream a
// Pebble snapshot without holding u.mu, so the whole set is never copied into RAM
// and ConnectBlock keeps running during long RPC scans (dumptxoutset, hash_serialized).
// In-memory caches sort their keys under the read lock. e.PkScript is valid only inside fn.
func (u *UtxoCache) forEachCoinSorted(fn func(k [36]byte, e UtxoEntry) bool) error {
	u.lock()
	if u.db == nil {
		defer u.unlock()
		keys := make([][36]byte, 0, len(u.coins))
		for k := range u.coins {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return string(keys[i][:]) < string(keys[j][:]) })
		var scratch [utxoInlineScript]byte
		for _, k := range keys {
			c := u.coins[k]
			if c.spent() {
				continue
			}
			if !fn(k, UtxoEntry{Value: c.value, Height: int64(c.height), Coinbase: c.coinbase(),
				PkScript: u.pkScriptLocked(k, &c, &scratch, false)}) {
				return nil
			}
		}
		return nil
	}
	if err := u.flushLocked(); err != nil {
		u.unlock()
		return err
	}
	it, err := u.db.iter()
	u.unlock()
	if err != nil {
		return err
	}
	defer it.it.Close()
	for it.it.First(); it.it.Valid(); it.it.Next() {
		kb := it.it.Key()
		if len(kb) != 37 {
			continue
		}
		var k [36]byte
		copy(k[:], kb[1:])
		e, ok := decodeUtxoCoinValue(it.it.Value())
		if !ok {
			continue
		}
		if !fn(k, e) {
			return nil
		}
	}
	return it.it.Close()
}

// ImportLegacySnapshot streams a utxo.cache file straight into the chainstate without
// materialising the coin map in RAM, then removes the file. The cache must be disk
// backed and empty. Returns the number of coins imported.
func (u *UtxoCache) ImportLegacySnapshot(path string) (int64, error) {
	if u == nil {
		return 0, fmt.Errorf("chainstate import: nil cache")
	}
	u.lock()
	defer u.unlock()
	d := u.db
	if d == nil {
		return 0, fmt.Errorf("chainstate import: cache is not disk backed")
	}
	if d.tip >= 0 || len(u.coins) > 0 {
		return 0, fmt.Errorf("chainstate import: chainstate not empty (tip %d)", d.tip)
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var fileSize int64
	if st, err := f.Stat(); err == nil {
		fileSize = st.Size()
	}
	cr := newSnapshotChunkReader(f, 16<<20)
	hdr, err := cr.readBytes(24)
	if err != nil {
		return 0, err
	}
	if string(hdr[0:4]) != utxoSnapshotMagic {
		return 0, fmt.Errorf("utxo snapshot: bad magic")
	}
	ver := binary.LittleEndian.Uint32(hdr[4:8])
	if ver != utxoSnapshotVersion && ver != utxoSnapshotVersionV1 {
		return 0, fmt.Errorf("utxo snapshot: unsupported version %d", ver)
	}
	tip := int64(binary.LittleEndian.Uint64(hdr[8:16]))
	n := binary.LittleEndian.Uint64(hdr[16:24])
	fixedLen := 57
	if ver < utxoSnapshotVersion {
		fixedLen = 56
	}
	// Mark the import as a pending range so a crash mid-import leaves a chainstate
	// that is rebuilt from genesis instead of a silently truncated coin set.
	pm, _ := json.Marshal(struct{ From, To int64 }{-1, tip})
	if err := d.db.Set(utxoMetaPending, pm, pebble.Sync); err != nil {
		return 0, err
	}
	b := d.db.NewBatch()
	val := make([]byte, 0, 64)
	var imported int64
	for i := uint64(0); i < n; i++ {
		fixed, err := cr.readBytes(fixedLen)
		if err != nil {
			b.Close()
			return imported, err
		}
		var k [36]byte
		copy(k[:], fixed[0:36])
		value := int64(binary.LittleEndian.Uint64(fixed[36:44]))
		height := int64(binary.LittleEndian.Uint64(fixed[44:52]))
		var slen uint32
		coinbase := false
		if ver >= utxoSnapshotVersion {
			coinbase = fixed[52] != 0
			slen = binary.LittleEndian.Uint32(fixed[53:57])
		} else {
			slen = binary.LittleEndian.Uint32(fixed[52:56])
		}
		if slen > 10_000 {
			b.Close()
			return imported, fmt.Errorf("utxo snapshot: script too large")
		}
		var pk []byte
		if slen > 0 {
			pk, err = cr.readBytes(int(slen))
			if err != nil {
				b.Close()
				return imported, err
			}
		}
		val = encodeUtxoCoinValue(val, value, int32(height), coinbase, pk)
		if err := b.Set(utxoCoinKey(k), val, nil); err != nil {
			b.Close()
			return imported, err
		}
		imported++
		if b.Len() >= utxoDBBatchBytes {
			if err := b.Commit(pebble.NoSync); err != nil {
				b.Close()
				return imported, err
			}
			b.Close()
			b = d.db.NewBatch()
		}
		if i&0x3ffff == 0 || i+1 == n {
			SetBootStatus(BootStatus{
				Stage:      "utxo",
				File:       "utxo.cache",
				BytesDone:  int64(float64(fileSize) * float64(i+1) / float64(n)),
				BytesTotal: fileSize,
				ItemsDone:  i + 1,
				ItemsTotal: n,
				Detail:     fmt.Sprintf("Moving UTXO snapshot into disk chainstate · %d / %d outputs", i+1, n),
			})
		}
	}
	if err := b.Set(utxoMetaTip, []byte(strconv.FormatInt(tip, 10)), nil); err != nil {
		b.Close()
		return imported, err
	}
	if err := b.Set(utxoMetaCount, []byte(strconv.FormatInt(imported, 10)), nil); err != nil {
		b.Close()
		return imported, err
	}
	if err := b.Delete(utxoMetaPending, nil); err != nil {
		b.Close()
		return imported, err
	}
	if err := b.Commit(pebble.Sync); err != nil {
		b.Close()
		return imported, err
	}
	b.Close()
	d.tip, d.count = tip, imported
	d.pendingFrom, d.pendingTo = -1, -1
	u.tipHeight = tip
	u.count = imported
	d.writeTipSidecar()
	_ = f.Close()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		// Not fatal: the next start sees a non-empty chainstate and skips the import.
		_ = os.Rename(path, path+".migrated")
	}
	return imported, nil
}

// SetBootStatusIfBooting updates the boot banner detail only while the boot screen is
// still showing (flushes during normal operation must not re-open it).
func SetBootStatusIfBooting(detail string) {
	if BootIsReady() {
		return
	}
	st := BootStatusSnapshot()
	st.Detail = detail
	SetBootStatus(st)
}
