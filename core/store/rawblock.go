// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dogego/wire"
)

// RawBlockStore keeps full block message payloads on disk (per-file and/or bundled blk*.dat).
type RawBlockStore struct {
	dir        string
	opts       BlockStorageOpts
	mu         sync.Mutex
	txIndex    *TxIndex
	addrIndex  *AddrIndex
	indexingOn bool
	// deferIndexing, when set and true, skips tx/addr IndexBlock on Put (Core indexes on connect;
	// per-txid files during deep body IBD dominate disk I/O and starve block download).
	deferIndexing func() bool
	sideband      *BlockPutSideband
	readCache     *rawBlockReadCache
	compStats     *compressionStatsCache
	bytesDisk     *bytesOnDiskCache // total (BytesOnDisk)
	blkBytes      *blkSealedSizes   // blk*.dat only (sumBlkDatBytes)
	manifestOK    bool
	writeBehind   *ibdWriteBehind
	closed        atomic.Bool
	// fileCount is -1 until first Count/FastCount refresh; then maintained on Put/Remove.
	fileCount atomic.Int64
	// probeMu/probeCur coalesce concurrent full bundled-store probes (single flight).
	probeMu  sync.Mutex
	probeCur *bundledProbeFlight
	// payloadBytes is on-disk rawblocks size; filled by a background walk then incremented on Put.
	payloadBytes      atomic.Int64
	payloadBytesReady atomic.Bool
	payloadWalkOnce   sync.Once
	// bundledTip caches the highest blkNNNNN.dat append tip so Put never ReadDir's a hybrid
	// rawblocks/ tree that still contains hundreds of thousands of leftover hash.bin files.
	bundledTipValid bool
	bundledTipNum   uint32
	bundledTipSize  int64
	// bundledAppendMu serializes blk*.dat appends without holding s.mu across disk I/O
	// (otherwise claim planning / Get starve while one Put OpenFile+Write runs on NTFS).
	bundledAppendMu      sync.Mutex
	bundledFile          *os.File
	bundledFileNum       uint32
	legacyMigrateStarted atomic.Bool
	// locMem is the append-only locator journal + RAM map (Core-class IBD persist).
	locMemOnce sync.Once
	locMem     *locatorMem
	// bundledRead keeps the last blk*.dat open so sequential Get (wallet scan, connect)
	// does not Open/Close the same file per height on NTFS.
	bundledReadMu   sync.Mutex
	bundledReadFile *os.File
	bundledReadNum  uint32
	// blkSeenAt caches a successful Stat of blkNNNNN.dat (guarded by mu). Has
	// was one Stat per height, so a genesis walk of 6M heights held mu for an hour.
	blkSeenAt map[uint32]time.Time
	// removeGen changes on every Remove; contigMemo is only reused while it matches.
	removeGen  atomic.Uint64
	contigMemo atomic.Pointer[rawContigMemo]
}

const blkSeenTTL = 2 * time.Second

// OpenRawBlockStore creates datadir/rawblocks with default per-file layout.
func OpenRawBlockStore(datadir string) (*RawBlockStore, error) {
	return OpenRawBlockStoreWithOpts(datadir, DefaultBlockStorageOpts())
}

// OpenRawBlockStoreWithOpts opens raw block storage using layout/zstd from config, reconciled
// with rawblocks/storage.json when the chain folder was already initialized.
func OpenRawBlockStoreWithOpts(datadir string, requested BlockStorageOpts) (*RawBlockStore, error) {
	d := filepath.Join(datadir, "rawblocks")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	opts := ResolveBlockStorageOpts(requested, d)
	// Persist upgrades immediately so the dashboard/layout matches new Puts even before
	// the first block arrives (old per-file bodies remain readable).
	if from, to, up := BlockStorageUpgrade(requested, d); up {
		_ = saveBlockStorageManifest(d, to)
		_ = from
	}
	s := &RawBlockStore{
		dir:       d,
		opts:      opts,
		readCache: newRawBlockReadCache(rawBlockReadCacheMax),
	}
	s.fileCount.Store(-1)
	if !testing.Testing() {
		// Per-file: many workers. Bundled: single flusher (append offsets must be serial).
		s.writeBehind = newIBDWriteBehind(s)
	}
	if opts.Layout == BlockLayoutBundled && !testing.Testing() {
		s.StartLegacyPerFileBinMigration()
	}
	return s, nil
}

// EnableWriteBehind starts RAM staging + async disk flush (on by default outside tests).
func (s *RawBlockStore) EnableWriteBehind() {
	if s == nil || s.writeBehind != nil {
		return
	}
	s.writeBehind = newIBDWriteBehind(s)
}

// WriteBehindNearCapacity reports whether the IBD RAM write-behind buffer is at or above frac full.
// claimBatch pauses new getdata when true so Put does not block the P2P read path.
func (s *RawBlockStore) WriteBehindNearCapacity(frac float64) bool {
	if s == nil || s.writeBehind == nil {
		return false
	}
	return s.writeBehind.nearCapacity(frac)
}

// SetWriteBehindMaxBytes lowers or restores the IBD RAM ingest buffer budget (mempressure).
// n <= 0 restores the default 512 MiB cap.
func (s *RawBlockStore) SetWriteBehindMaxBytes(n int64) {
	if s == nil || s.writeBehind == nil {
		return
	}
	s.writeBehind.setMaxBytes(n)
}

// WriteBehindQueuedBytes is the RAM still waiting to be written. Lowering the
// cap does not drop these bodies. New stages fail until the workers drain them.
func (s *RawBlockStore) WriteBehindQueuedBytes() int64 {
	if s == nil || s.writeBehind == nil {
		return 0
	}
	return s.writeBehind.queuedBytes()
}

// StorageOpts returns the effective on-disk block storage options.
func (s *RawBlockStore) StorageOpts() BlockStorageOpts {
	if s == nil {
		return DefaultBlockStorageOpts()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opts
}

// SetBlockPutSideband configures post-store hooks (aux journal patch, mempool prune).
func (s *RawBlockStore) SetBlockPutSideband(b *BlockPutSideband) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sideband = b
}

// EnableTxIndexing registers a TxIndex to update whenever Put succeeds (full-node explorer mode).
func (s *RawBlockStore) EnableTxIndexing(ix *TxIndex, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.txIndex = ix
	s.indexingOn = on && ix != nil
}

// EnableAddrIndexing registers an AddrIndex to update whenever Put succeeds (explorer address search).
func (s *RawBlockStore) EnableAddrIndexing(ix *AddrIndex, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addrIndex = ix
	if on && ix != nil {
		// addr index requires tx index for cross-block prevout resolution during IBD.
	}
}

// SetDeferIndexing skips tx/addr IndexBlock on Put while fn returns true (deep body IBD).
// Call IndexStoredBlock after ConnectBlock so the index tracks chainActive instead.
func (s *RawBlockStore) SetDeferIndexing(fn func() bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deferIndexing = fn
}

// IndexStoredBlock updates tx/addr indexes for a stored block (ConnectBlock path; ignores defer).
func (s *RawBlockStore) IndexStoredBlock(hashLE [32]byte, raw []byte) {
	if s == nil || len(raw) < 80 {
		return
	}
	s.mu.Lock()
	ix := s.txIndex
	addrIx := s.addrIndex
	on := s.indexingOn
	s.mu.Unlock()
	if !on || ix == nil {
		return
	}
	if err := ix.IndexBlock(hashLE, raw); err != nil {
		fmt.Fprintf(os.Stderr, "tx index (connect): %v\n", err)
	}
	if addrIx != nil {
		if err := addrIx.IndexBlock(hashLE, raw); err != nil {
			fmt.Fprintf(os.Stderr, "addr index (connect): %v\n", err)
		}
	}
}

func (s *RawBlockStore) pathFor(hashLE [32]byte) string {
	name := hex.EncodeToString(hashLE[:])
	return filepath.Join(s.dir, name+".bin")
}

// HasLegacyPerFileBodies reports leftover hash.bin payloads after a bundled upgrade
// (still in rawblocks/ root or already moved under rawblocks/legacy/).
func (s *RawBlockStore) HasLegacyPerFileBodies() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	if dirHasHashBin(filepath.Join(dir, legacyPerFileSubdir)) {
		return true
	}
	return dirHasHashBin(dir)
}

func (s *RawBlockStore) ensureManifestLocked() error {
	if s.manifestOK {
		return nil
	}
	if err := saveBlockStorageManifest(s.dir, s.opts); err != nil {
		return err
	}
	s.manifestOK = true
	return nil
}

// Has reports whether a block payload exists (RAM write-behind or disk).
func (s *RawBlockStore) Has(hashLE [32]byte) bool {
	if s.writeBehind != nil && s.writeBehind.has(hashLE) {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasLocked(hashLE)
}

// Put writes the raw block bytes (full serialized block as in the P2P "block" message body).
func (s *RawBlockStore) Put(hashLE [32]byte, raw []byte) error {
	return s.putInternal(hashLE, raw, true)
}

// PutValidated writes a payload that was already checked with ValidateBlockPayload
// (download-first staging path - avoids a second merkle walk per block).
func (s *RawBlockStore) PutValidated(hashLE [32]byte, raw []byte) error {
	return s.putInternal(hashLE, raw, false)
}

func (s *RawBlockStore) putInternal(hashLE [32]byte, raw []byte, revalidate bool) error {
	if len(raw) < 80 {
		return fmt.Errorf("raw block too short %d", len(raw))
	}
	if revalidate {
		if err := wire.ValidateBlockPayload(raw, hashLE); err != nil {
			return fmt.Errorf("block validate: %w", err)
		}
	}
	s.mu.Lock()
	had := s.hasLocked(hashLE)
	if s.writeBehind != nil && s.writeBehind.has(hashLE) {
		had = true
	}
	if err := s.ensureManifestLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	layout := s.opts.Layout
	ix := s.txIndex
	addrIx := s.addrIndex
	on := s.indexingOn
	deferIdx := s.deferIndexing
	sb := s.sideband
	useBehind := s.writeBehind != nil && !writeBehindTestHooksActive()
	var putErr error
	if useBehind {
		s.mu.Unlock()
		if had {
			return nil
		}
		putErr = s.writeBehind.stage(hashLE, raw)
		if errors.Is(putErr, ErrWriteBehindFull) {
			// A validated body must have durable ownership before its network lease is
			// released. Falling back to the normal writer provides backpressure at the
			// storage boundary instead of creating a second, unbounded ownership state
			// in the downloader.
			if layout == BlockLayoutBundled {
				putErr = s.putBundled(hashLE, raw)
			} else {
				putErr = s.putPerFile(hashLE, raw)
			}
		}
	} else if layout == BlockLayoutBundled {
		s.mu.Unlock()
		putErr = s.putBundled(hashLE, raw)
	} else {
		// Per-file IBD: do not hold s.mu across WriteFile/Rename. Parallel getdata
		// lanes were serializing on NTFS while the contiguous hole sat idle.
		s.mu.Unlock()
		putErr = s.putPerFile(hashLE, raw)
	}
	if putErr != nil {
		return putErr
	}
	if !had {
		s.bumpFileCount(1)
		s.bumpPayloadBytes(int64(len(raw)))
		s.InvalidateCompressionStatsCache()
		s.InvalidateBytesOnDiskCache()
	}
	skipIndex := deferIdx != nil && deferIdx()
	if on && ix != nil && !skipIndex {
		if err := ix.IndexBlock(hashLE, raw); err != nil {
			fmt.Fprintf(os.Stderr, "tx index (block stored): %v\n", err)
		}
	}
	if addrIx != nil && on && !skipIndex {
		if err := addrIx.IndexBlock(hashLE, raw); err != nil {
			fmt.Fprintf(os.Stderr, "addr index (block stored): %v\n", err)
		}
	}
	if sb != nil {
		sb.AfterPut(hashLE, raw)
	}
	if s.readCache != nil && !useBehind {
		s.readCache.put(hashLE, raw)
	}
	return nil
}

func (s *RawBlockStore) hasLocked(hashLE [32]byte) bool {
	if loc, ok, err := s.lookupBlockLocator(hashLE); err == nil && ok {
		if loc.FileNum == perFileLocatorNum {
			_, found := s.resolvePerFilePath(hashLE)
			return found
		}
		if at, ok := s.blkSeenAt[loc.FileNum]; ok && time.Since(at) < blkSeenTTL {
			return true
		}
		if _, err := os.Stat(bundledBlkPath(s.dir, loc.FileNum)); err != nil {
			delete(s.blkSeenAt, loc.FileNum)
			return false
		}
		if s.blkSeenAt == nil {
			s.blkSeenAt = make(map[uint32]time.Time)
		}
		s.blkSeenAt[loc.FileNum] = time.Now()
		return true
	}
	// Bundled IBD: never Stat hash.bin on a hybrid rawblocks/ tree (can be 200k+ files).
	// Leftover per-file bodies are still readable via Get's fallback for connect.
	if s.opts.Layout == BlockLayoutBundled {
		return false
	}
	_, found := s.resolvePerFilePath(hashLE)
	return found
}

// Remove deletes a stored block (locator and optional per-file copy).
func (s *RawBlockStore) Remove(hashLE [32]byte) error {
	s.removeGen.Add(1)
	s.mu.Lock()
	had := s.hasLocked(hashLE)
	if s.writeBehind != nil && s.writeBehind.has(hashLE) {
		had = true
	}
	if s.locMem != nil {
		s.locMem.remove(hashLE)
	}
	_ = removeBlockLocator(s.locatorRoot(), hashLE)
	root := s.pathFor(hashLE)
	legacy := s.legacyPathFor(hashLE)
	s.mu.Unlock()
	removed := false
	for _, path := range []string{root, legacy} {
		if _, err := os.Stat(path); err == nil {
			if err := os.Remove(path); err != nil {
				return err
			}
			removed = true
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if had || removed {
		if had {
			s.bumpFileCount(-1)
		}
		s.InvalidateCompressionStatsCache()
		s.InvalidateBytesOnDiskCache()
	}
	if s.writeBehind != nil {
		s.writeBehind.drop(hashLE)
	}
	if s.readCache != nil {
		s.readCache.drop(hashLE)
	}
	return nil
}

// Get returns the stored raw block payload for this block id (LE), or an error if missing.
func (s *RawBlockStore) Get(hashLE [32]byte) ([]byte, error) {
	if s.writeBehind != nil {
		if b, ok := s.writeBehind.get(hashLE); ok {
			return b, nil
		}
	}
	if s.readCache != nil {
		if b, ok := s.readCache.get(hashLE); ok {
			return b, nil
		}
	}
	if loc, ok, err := s.lookupBlockLocator(hashLE); err == nil && ok && loc.FileNum != perFileLocatorNum {
		b, err := s.readBundledCached(loc, hashLE)
		if err != nil {
			return nil, err
		}
		if s.readCache != nil {
			s.readCache.put(hashLE, b)
		}
		return b, nil
	}
	s.mu.Lock()
	b, err := s.getLocked(hashLE)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.readCache != nil {
		s.readCache.put(hashLE, b)
	}
	return b, nil
}

func (s *RawBlockStore) getLocked(hashLE [32]byte) ([]byte, error) {
	if loc, ok, err := s.lookupBlockLocator(hashLE); err == nil && ok {
		if loc.FileNum == perFileLocatorNum {
			return s.readPerFileLocator(hashLE, loc)
		}
		return s.getViaLocator(hashLE)
	}
	// Bundled layout normally requires a locator. After a perfile→bundled upgrade,
	// leftover hash.bin bodies still sit on disk and HasStoredBody finds them via Stat.
	// Fall back to the per-file payload so ConnectTip does not stall with
	// "block not in store" while contiguous coverage already includes those heights.
	if s.opts.Layout == BlockLayoutBundled {
		if b, err := s.getPerFile(hashLE); err == nil {
			return b, nil
		}
		return nil, fmt.Errorf("block not in store")
	}
	return s.getPerFile(hashLE)
}

// Dir returns the rawblocks directory path.
func (s *RawBlockStore) Dir() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dir
}

// Flush waits for write-behind workers to finish persisting staged bodies.
func (s *RawBlockStore) Flush() error {
	if s == nil || s.writeBehind == nil {
		return nil
	}
	s.writeBehind.Flush()
	return nil
}

// PayloadBytesReady is true after the background rawblocks size walk has finished.
func (s *RawBlockStore) PayloadBytesReady() bool {
	return s != nil && s.payloadBytesReady.Load()
}

func (s *RawBlockStore) bumpFileCount(delta int64) {
	for {
		cur := s.fileCount.Load()
		if cur < 0 {
			return
		}
		next := cur + delta
		if next < 0 {
			next = 0
		}
		if s.fileCount.CompareAndSwap(cur, next) {
			return
		}
	}
}

func (s *RawBlockStore) bumpPayloadBytes(delta int64) {
	if s == nil || delta == 0 {
		return
	}
	if s.opts.Layout == BlockLayoutBundled {
		return
	}
	next := s.payloadBytes.Add(delta)
	if next < 0 {
		s.payloadBytes.Store(0)
	}
}

func bundledBlkDatName(name string) bool {
	return len(name) >= 7 && name[:3] == "blk" && filepath.Ext(name) == ".dat"
}

func (s *RawBlockStore) locatorJournalBytes() int64 {
	if s == nil {
		return 0
	}
	st, err := os.Stat(locatorJournalPath(s.locatorRoot()))
	if err != nil {
		return 0
	}
	return st.Size()
}

// BytesOnDisk sums occupied rawblocks/ bytes: live blk*.dat stats, leftover hash.bin /
// locators from a background walk, plus RAM still waiting on write-behind.
// The UI/RPC path never Walks the per-file tree.
func (s *RawBlockStore) BytesOnDisk() (int64, error) {
	if s == nil {
		return 0, nil
	}
	if !s.payloadBytesReady.Load() {
		go s.ensurePayloadBytes()
	}
	blk, err := s.sumBlkDatBytes()
	if err != nil {
		return 0, err
	}
	extra := s.payloadBytes.Load()
	if extra < 0 {
		extra = 0
	}
	n := blk + extra
	if s.writeBehind != nil {
		n += s.writeBehind.queuedBytes()
	}
	if !s.payloadBytesReady.Load() {
		n += s.locatorJournalBytes()
	}
	if n < 0 {
		return 0, nil
	}
	return n, nil
}

// RefreshPayloadBytes runs the leftover .bin size walk once (call from node startup, not the UI path).
func (s *RawBlockStore) RefreshPayloadBytes() {
	s.ensurePayloadBytes()
}

func (s *RawBlockStore) ensurePayloadBytes() {
	if s == nil {
		return
	}
	s.payloadWalkOnce.Do(func() {
		total, err := s.scanNonBlkBytes()
		if err != nil {
			return
		}
		if total < 0 {
			total = 0
		}
		for {
			cur := s.payloadBytes.Load()
			if total <= cur {
				break
			}
			if s.payloadBytes.CompareAndSwap(cur, total) {
				break
			}
		}
		s.payloadBytesReady.Store(true)
	})
}

// sumBlkDatBytes sums blk*.dat sizes. Appends only go to the newest file and
// nothing truncates or deletes blk files in-process, so every file before the
// newest is sealed: its size is cached and only the tail files are stat'ed.
func (s *RawBlockStore) sumBlkDatBytes() (int64, error) {
	s.mu.Lock()
	root := s.dir
	if s.blkBytes == nil {
		s.blkBytes = &blkSealedSizes{}
	}
	c := s.blkBytes
	s.mu.Unlock()
	if root == "" {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var tail int64
	last := int64(-1)
	for i := c.sealedN; i < maxBlkDatFiles; i++ {
		st, err := os.Stat(bundledBlkPath(root, i))
		if err != nil {
			if os.IsNotExist(err) {
				break
			}
			return 0, err
		}
		if last >= 0 {
			c.sealedBytes += tail
			c.sealedN = uint32(last) + 1
		}
		last, tail = int64(i), st.Size()
	}
	return c.sealedBytes + tail, nil
}

const maxBlkDatFiles = 20000

type blkSealedSizes struct {
	mu          sync.Mutex
	sealedN     uint32
	sealedBytes int64
}

// SumBundledBlkDatBytes stats sequential blkNNNNN.dat files (cheap; does not walk leftover *.bin).
func SumBundledBlkDatBytes(rawDir string) (int64, error) {
	if rawDir == "" {
		return 0, nil
	}
	var total int64
	const maxBlkFiles = 20000
	for i := uint32(0); i < maxBlkFiles; i++ {
		st, err := os.Stat(bundledBlkPath(rawDir, i))
		if err != nil {
			if os.IsNotExist(err) {
				break
			}
			return 0, err
		}
		total += st.Size()
	}
	return total, nil
}

func (s *RawBlockStore) scanBytesOnDisk() (int64, error) {
	blk, err := s.sumBlkDatBytes()
	if err != nil {
		return 0, err
	}
	extra, err := s.scanNonBlkBytes()
	if err != nil {
		return 0, err
	}
	return blk + extra, nil
}

func (s *RawBlockStore) scanNonBlkBytes() (int64, error) {
	s.mu.Lock()
	root := s.dir
	s.mu.Unlock()
	if root == "" {
		return 0, nil
	}
	var total int64
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if bundledBlkDatName(info.Name()) {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total, err
}

type bytesOnDiskCache struct {
	mu      sync.Mutex
	scanned time.Time
	ttl     time.Duration
	bytes   int64
	err     error
}

// CachedBytesOnDisk returns on-disk rawblocks bytes without blocking IBD on a tree walk.
// Honours ttl: serves a fresh/stale cached total and refreshes in the background when stale
// so getblockchaininfo never waits on a cold blk*.dat re-stat under load.
func (s *RawBlockStore) CachedBytesOnDisk(ttl time.Duration) (int64, error) {
	if s == nil {
		return 0, nil
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	s.mu.Lock()
	if s.bytesDisk == nil {
		s.bytesDisk = &bytesOnDiskCache{ttl: ttl}
	}
	cache := s.bytesDisk
	s.mu.Unlock()

	cache.mu.Lock()
	have := !cache.scanned.IsZero() && cache.err == nil
	fresh := have && time.Since(cache.scanned) < ttl
	cached := cache.bytes
	cachedErr := cache.err
	cache.mu.Unlock()
	if fresh {
		return cached, nil
	}

	type result struct {
		n   int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := s.BytesOnDisk()
		cache.mu.Lock()
		if err == nil {
			cache.bytes, cache.err, cache.scanned = n, nil, time.Now()
			cache.ttl = ttl
		} else {
			cache.err = err
		}
		cache.mu.Unlock()
		done <- result{n, err}
	}()

	if have {
		// Stale-but-usable: return immediately; refresh finishes in the background.
		go func() { <-done }()
		return cached, cachedErr
	}
	select {
	case r := <-done:
		return r.n, r.err
	case <-time.After(750 * time.Millisecond):
		// First call under load: do not stall RPC; next poll gets the filled cache.
		return 0, nil
	}
}

func (s *RawBlockStore) scanFileCount() (int, error) {
	// Journal map is the primary locator set during IBD; per-hash files are legacy.
	n := 0
	if lm := s.ensureLocatorMem(); lm != nil {
		lm.mu.RLock()
		n = len(lm.m)
		lm.mu.RUnlock()
		extra, err := countLegacyLocatorsNotInJournal(s.locatorRoot(), lm)
		if err != nil {
			return 0, err
		}
		n += extra
	} else {
		legacy, err := countBlockLocators(s.locatorRoot())
		if err != nil {
			return 0, err
		}
		n = legacy
	}
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return n, err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".bin" {
			continue
		}
		hexName := e.Name()[:len(e.Name())-4]
		b, err := hex.DecodeString(hexName)
		if err != nil || len(b) != 32 {
			continue
		}
		var hashLE [32]byte
		copy(hashLE[:], b)
		if _, ok, _ := s.lookupBlockLocator(hashLE); ok {
			continue
		}
		n++
	}
	return n, nil
}

// bundledLocatorCount is the stored-body count from the in-memory locator journal
// (one record per committed blk*.dat body). ok is false when the journal is empty.
func (s *RawBlockStore) bundledLocatorCount() (n int64, ok bool) {
	lm := s.ensureLocatorMem()
	if lm == nil {
		return 0, false
	}
	lm.mu.RLock()
	n = int64(len(lm.m))
	lm.mu.RUnlock()
	return n, n > 0
}

// ReconcileCountCacheFromDisk refreshes the file counter from on-disk block locators and legacy *.bin.
//
// Bundled layout counts locators.jnl records (microseconds). It never walks every
// blk*.dat record header: live, that probe ran for 16 hours on a 6.4M-block store
// while the main startup goroutine, the dashboard summary and RPC getblockcount
// all sat behind it in FastCount.
func (s *RawBlockStore) ReconcileCountCacheFromDisk() {
	if s == nil {
		return
	}
	if s.StorageOpts().Layout == BlockLayoutBundled {
		if n, ok := s.bundledLocatorCount(); ok {
			if n > s.fileCount.Load() {
				s.fileCount.Store(n)
			}
			return
		}
		tip, err := s.ProbeBundledContiguousTip()
		if err != nil {
			return
		}
		if tip < 0 {
			s.fileCount.Store(0)
			return
		}
		s.fileCount.Store(int64(tip) + 1)
		return
	}
	n, err := s.scanFileCount()
	if err != nil {
		return
	}
	s.fileCount.Store(int64(n))
}

// FastCount returns stored block count using a cached counter when available.
// It never blocks on a whole-store blk*.dat walk; bundled stores without a cached
// counter answer from the locator journal.
func (s *RawBlockStore) FastCount() (int, error) {
	if s == nil {
		return 0, nil
	}
	if n := s.fileCount.Load(); n >= 0 {
		return int(n), nil
	}
	if s.StorageOpts().Layout == BlockLayoutBundled {
		if n, ok := s.bundledLocatorCount(); ok {
			s.fileCount.CompareAndSwap(-1, n)
			return int(n), nil
		}
		s.probeMu.Lock()
		inFlight := s.probeCur != nil
		s.probeMu.Unlock()
		if inFlight {
			// A recovery probe is already walking the store; do not queue behind it.
			return 0, nil
		}
		tip, err := s.ProbeBundledContiguousTip()
		if err != nil {
			return 0, err
		}
		if tip < 0 {
			return 0, nil
		}
		return int(tip) + 1, nil
	}
	n, err := s.scanFileCount()
	if err != nil {
		return 0, err
	}
	s.fileCount.Store(int64(n))
	return n, nil
}

// Count returns how many blocks are stored (uses FastCount).
func (s *RawBlockStore) Count() (int, error) {
	return s.FastCount()
}

// InvalidateBytesOnDiskCache clears cached on-disk byte totals (after bulk import).
func (s *RawBlockStore) InvalidateBytesOnDiskCache() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cache := s.bytesDisk
	s.mu.Unlock()
	if cache == nil {
		return
	}
	cache.mu.Lock()
	cache.scanned = time.Time{}
	cache.mu.Unlock()
}
