// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"dogego/pow"
)

// headerReadWindowHeights is one P2P getheaders batch: IBD claim/contiguous walks
// consecutive heights, so one 160 KiB read serves 2000 ReadHeaderAt calls.
const headerReadWindowHeights = 2000

// HeaderJournal appends raw 80-byte non-auxpow headers sequentially (monolith headers.bin or segment files under headers/seg/).
type HeaderJournal struct {
	path     string // monolith path; empty when using segments
	chainDir string
	seg      *headerSegmentLayout
	// hashCache answers "block id at height" without a header read + SHA256d per IBD probe.
	hashCache headerHashCache
	// heightIdx is the repair index: block id to height for the whole chain.
	// HeightByBlockHashLE stays limited to the recent tip so getheaders cannot
	// hash millions of headers. Chainstate repair looks up older funding
	// blocks here, and the index is built once instead of once per block.
	heightIdx headerHeightIndex
	mu        sync.RWMutex
	// cachedCount/cachedTip avoid Stat on every dashboard poll (-1 = refresh from disk).
	cachedCount atomic.Int64
	cachedTip   atomic.Int64
	// rewindGen advances before and after every TruncateToHeight. A reader
	// that sees the same value around a header walk saw no rewind.
	rewindGen atomic.Uint64
	// tipUnix is the header tip nTime. The dashboard reads it without opening
	// a header file, so a busy segment lock cannot freeze the page on an old age.
	tipUnix atomic.Int64
	// seenClamp is the segment tipClampGen already applied to cachedTip.
	seenClamp atomic.Uint64
	// winStart/winBytes cache a contiguous slice of the monolith so IBD does not
	// Open+Seek+Read+Close headers.bin (500+ MiB at mainnet tip) per height.
	winStart int64
	winBytes []byte
}

// OpenHeaderJournal opens or creates the journal; if empty, writes genesis80 as the first record.
func OpenHeaderJournal(path string, genesis80 []byte) (*HeaderJournal, error) {
	if len(genesis80) != 80 {
		return nil, fmt.Errorf("genesis header must be 80 bytes")
	}
	j := &HeaderJournal{path: path, chainDir: filepath.Dir(path)}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() == 0 {
		if _, err := f.Write(genesis80[:]); err != nil {
			return nil, err
		}
		if err := f.Sync(); err != nil {
			return nil, err
		}
	} else if st.Size()%80 != 0 {
		if err := repairPartialHeaderJournalTail(f, st.Size()); err != nil {
			return nil, err
		}
	}
	j.refreshCountCache()
	j.seedTipTime()
	return j, nil
}

// headerTimeUnix is the 4-byte nTime at offset 68 of an 80-byte header.
func headerTimeUnix(h80 []byte) int64 {
	if len(h80) < 72 {
		return 0
	}
	return int64(binary.LittleEndian.Uint32(h80[68:72]))
}

// DashboardTip is the header tip for a dashboard poll. It never reads the
// journal from disk and never waits on the segment lock: a busy append used
// to freeze /api/summary on the last published height for as long as the lock
// was held (live: page stuck at 6433951 with header age 110s while the log
// had already connected later blocks).
func (j *HeaderJournal) DashboardTip() (tip int64, hashHex string, ok bool) {
	if j == nil {
		return -1, "", false
	}
	live, hash, liveOK := j.TipSnapshotNoWait()
	cached := j.cachedTip.Load()
	switch {
	case liveOK && cached > live:
		return cached, "", true
	case liveOK:
		return live, hash, true
	case cached >= 0:
		return cached, "", true
	default:
		return -1, "", false
	}
}

// TipTimeUnix is the tip header nTime, or 0 when it has not been published yet.
func (j *HeaderJournal) TipTimeUnix() int64 {
	if j == nil {
		return 0
	}
	return j.tipUnix.Load()
}

func (j *HeaderJournal) noteSegmentTipTime() {
	if j == nil || j.seg == nil {
		return
	}
	if t := j.seg.tipUnix.Load(); t > 0 {
		j.tipUnix.Store(t)
	}
}

// seedTipTime publishes nTime once at open so the first dashboard poll can
// show header age before the next header arrives.
func (j *HeaderJournal) seedTipTime() {
	if j == nil || j.tipUnix.Load() > 0 {
		return
	}
	if j.seg != nil {
		if t := j.seg.tipUnix.Load(); t > 0 {
			j.tipUnix.Store(t)
			return
		}
		if !j.seg.mu.TryRLock() {
			return
		}
		tip := j.seg.manifest.TipHeight
		var nTime int64
		if tip >= 0 {
			if h, err := j.seg.readAtUnlocked(tip); err == nil {
				nTime = headerTimeUnix(h)
			}
		}
		j.seg.mu.RUnlock()
		if nTime > 0 {
			j.seg.tipUnix.Store(nTime)
			j.tipUnix.Store(nTime)
		}
		return
	}
	tip := j.cachedTip.Load()
	if tip < 0 {
		return
	}
	if h, ok := j.headerFromWindow(tip); ok {
		if n := headerTimeUnix(h); n > 0 {
			j.tipUnix.Store(n)
		}
		return
	}
	if h, err := j.ReadHeaderAt(tip); err == nil {
		if n := headerTimeUnix(h); n > 0 {
			j.tipUnix.Store(n)
		}
	}
}

func (j *HeaderJournal) invalidateCountCache() {
	j.cachedCount.Store(-1)
	j.cachedTip.Store(-1)
}

func (j *HeaderJournal) refreshCountCache() {
	if j == nil {
		return
	}
	j.mu.RLock()
	j.reconcileCountCacheLocked()
	j.mu.RUnlock()
}

// reconcileCountCacheLocked updates cachedCount/cachedTip from on-disk size.
// Caller must hold j.mu (read or write).
func (j *HeaderJournal) reconcileCountCacheLocked() {
	if j == nil {
		return
	}
	if j.seg != nil {
		if m, ok := readSegmentManifestFile(j.chainDir); ok {
			n := m.TipHeight + 1
			j.cachedCount.Store(n)
			j.cachedTip.Store(m.TipHeight)
			return
		}
		j.seg.mu.RLock()
		n := j.seg.countLocked()
		j.seg.mu.RUnlock()
		j.cachedCount.Store(n)
		if n > 0 {
			j.cachedTip.Store(n - 1)
		} else {
			j.cachedTip.Store(-1)
		}
		return
	}
	st, err := os.Stat(j.path)
	if err != nil || st.Size()%80 != 0 {
		j.invalidateCountCache()
		return
	}
	n := st.Size() / 80
	j.cachedCount.Store(n)
	j.cachedTip.Store(n - 1)
}

// ReconcileCountCacheFromDisk refreshes the tip/count cache from headers.bin (used before truncate/prune).
func (j *HeaderJournal) ReconcileCountCacheFromDisk() {
	if j == nil {
		return
	}
	j.mu.RLock()
	j.reconcileCountCacheLocked()
	j.mu.RUnlock()
}

// repairPartialHeaderJournalTail drops a torn trailing write (common after force-kill during append).
func repairPartialHeaderJournalTail(f *os.File, size int64) error {
	keep := (size / 80) * 80
	if keep < 80 {
		return fmt.Errorf("corrupt header journal size %d (less than one header)", size)
	}
	if err := f.Truncate(keep); err != nil {
		return fmt.Errorf("corrupt header journal size %d: truncate: %w", size, err)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "DogeGo: repaired headers.bin (dropped %d-byte partial record at end; tip height now %d). "+
		"Sync will continue from the last complete header.\n", size-keep, keep/80-1)
	return nil
}

// Count returns the number of stored headers (including genesis).
func (j *HeaderJournal) Count() (int64, error) {
	if j == nil {
		return 0, fmt.Errorf("nil journal")
	}
	if j.seg != nil {
		// Prefer atomics so RPC/UI polls never wait on appendBatch disk I/O
		// (segment write + manifest rename can block seg.mu for seconds on Windows).
		if n := j.cachedCount.Load(); n >= 0 {
			return n, nil
		}
		if tip, _, ok := j.TipSnapshotNoWait(); ok {
			c := tip + 1
			j.cachedCount.Store(c)
			j.cachedTip.Store(tip)
			return c, nil
		}
		j.seg.mu.RLock()
		c := j.seg.countLocked()
		j.seg.mu.RUnlock()
		j.cachedCount.Store(c)
		if c > 0 {
			j.cachedTip.Store(c - 1)
		} else {
			j.cachedTip.Store(-1)
		}
		return c, nil
	}
	st, err := os.Stat(j.path)
	if err != nil {
		return 0, err
	}
	if st.Size()%80 != 0 {
		return 0, fmt.Errorf("bad journal size %d", st.Size())
	}
	disk := st.Size() / 80
	if disk == 0 {
		return 0, nil
	}
	n := j.cachedCount.Load()
	if n >= 0 && n == disk {
		return n, nil
	}
	j.mu.Lock()
	j.reconcileCountCacheLocked()
	n = j.cachedCount.Load()
	j.mu.Unlock()
	return n, nil
}

// DiskTip returns the header tip from on-disk segment manifest without journal locks.
func (j *HeaderJournal) DiskTip() (int64, bool) {
	if j == nil {
		return -1, false
	}
	if j.HeaderLayout() == headerLayoutSegments {
		return ReadSegmentManifestTip(j.ChainDir())
	}
	tip, _, err := j.SyncTipFromDisk()
	return tip, err == nil && tip >= 0
}

// SyncTipFromDisk refreshes cached tip/count from on-disk header storage.
// Call before dashboard/RPC reads while dedicated or background header sync appends on other goroutines.
func (j *HeaderJournal) SyncTipFromDisk() (tip int64, count int64, err error) {
	if j == nil {
		return -1, 0, fmt.Errorf("nil journal")
	}
	if j.seg != nil {
		if err := j.seg.reloadManifestFromDisk(); err != nil {
			return -1, 0, err
		}
		if cp, cpErr := LoadHeaderSyncCheckpoint(j.chainDir); cpErr == nil && cp.HeaderCount > 0 {
			j.seg.mu.RLock()
			cur := j.seg.countLocked()
			j.seg.mu.RUnlock()
			if cur < cp.HeaderCount {
				j.seg.mu.Lock()
				j.seg.manifest.TipHeight = cp.TipHeight
				if cp.TipHashHex != "" {
					j.seg.manifest.TipHashHex = cp.TipHashHex
				}
				j.seg.mu.Unlock()
			}
		}
		// Count() serves the cached atomics; publish the reloaded tip or the
		// resync returns the stale height it was asked to correct.
		j.seg.mu.RLock()
		n := j.seg.countLocked()
		j.seg.mu.RUnlock()
		j.cachedCount.Store(n)
		j.cachedTip.Store(n - 1)
	}
	count, err = j.Count()
	if err != nil {
		return -1, 0, err
	}
	if count == 0 {
		return -1, 0, nil
	}
	return count - 1, count, nil
}

// LastTipHash returns the block hash of the last stored header (LE uint256 bytes).
func (j *HeaderJournal) LastTipHash() ([32]byte, error) {
	if j.seg != nil {
		j.seg.mu.RLock()
		tip := j.seg.manifest.TipHeight
		var h80 []byte
		var err error
		if tip < 0 {
			err = fmt.Errorf("journal too small")
		} else {
			h80, err = j.seg.readAtUnlocked(tip)
		}
		j.seg.mu.RUnlock()
		if err != nil && segmentShortRead(err) {
			j.seg.mu.Lock()
			j.seg.clampTipToReadableLocked()
			tip = j.seg.manifest.TipHeight
			if tip < 0 {
				err = fmt.Errorf("journal too small")
			} else {
				h80, err = j.seg.readAtUnlocked(tip)
			}
			j.seg.mu.Unlock()
			j.invalidateCountCache()
		}
		if err != nil {
			return [32]byte{}, err
		}
		return pow.BlockHashLE(h80), nil
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	f, err := os.Open(j.path)
	if err != nil {
		return [32]byte{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return [32]byte{}, err
	}
	if st.Size() < 80 {
		return [32]byte{}, fmt.Errorf("journal too small")
	}
	if _, err := f.Seek(st.Size()-80, io.SeekStart); err != nil {
		return [32]byte{}, err
	}
	var buf [80]byte
	if _, err := io.ReadFull(f, buf[:]); err != nil {
		return [32]byte{}, err
	}
	return pow.BlockHashLE(buf[:]), nil
}

// AppendHeaders appends validated 80-byte headers after the current tip (one syscall + sync per batch).
func (j *HeaderJournal) AppendHeaders(headers [][]byte) error {
	if len(headers) == 0 {
		return nil
	}
	buf := make([]byte, 0, len(headers)*80)
	for i, h := range headers {
		if len(h) != 80 {
			return fmt.Errorf("bad header len %d at index %d", len(h), i)
		}
		buf = append(buf, h...)
	}
	return j.appendHeaderBytes(buf)
}

// AppendWireHeaderBatch appends a contiguous wire80×N buffer (one write+sync per batch).
func (j *HeaderJournal) AppendWireHeaderBatch(buf []byte) error {
	return j.appendHeaderBytes(buf)
}

func (j *HeaderJournal) appendHeaderBytes(b []byte) error {
	if len(b) == 0 || len(b)%80 != 0 {
		return fmt.Errorf("bad header batch size %d", len(b))
	}
	if j.seg != nil {
		if err := j.seg.appendBatch(b); err != nil {
			// A partial commit or a clamp rewrote the manifest. Drop the
			// cached tip so the next getheaders reads the healed height.
			j.invalidateCountCache()
			return err
		}
		j.refreshCountCache()
		j.noteSegmentTipTime()
		j.InvalidateHashCache()
		return nil
	}
	j.mu.Lock()
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		j.mu.Unlock()
		return err
	}
	_, werr := f.Write(b)
	if serr := f.Sync(); serr != nil && werr == nil {
		werr = serr
	}
	if cerr := f.Close(); cerr != nil && werr == nil {
		werr = cerr
	}
	if werr == nil {
		j.winStart = 0
		j.winBytes = nil
		j.reconcileCountCacheLocked()
		j.InvalidateHashCache()
		if n := headerTimeUnix(b[len(b)-80:]); n > 0 {
			j.tipUnix.Store(n)
		}
	}
	j.mu.Unlock()
	if werr == nil && j.chainDir != "" {
		count := j.cachedCount.Load()
		if count > 0 {
			last := b[len(b)-80:]
			_ = SaveHeaderSyncCheckpoint(j.chainDir, HeaderSyncCheckpoint{
				Layout:       "monolith",
				TipHeight:    count - 1,
				HeaderCount:  count,
				JournalBytes: count * 80,
				TipHashHex:   pow.BlockHashHex(last),
			})
		}
	}
	return werr
}

// ReadAll returns every stored header (including genesis), in height order.
func (j *HeaderJournal) ReadAll() ([][]byte, error) {
	if j.seg != nil {
		return j.seg.readAllHeaders()
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	b, err := os.ReadFile(j.path)
	if err != nil {
		return nil, err
	}
	if len(b)%80 != 0 {
		return nil, fmt.Errorf("bad journal size %d", len(b))
	}
	n := len(b) / 80
	out := make([][]byte, 0, n)
	for i := 0; i < n; i++ {
		slice := b[i*80 : (i+1)*80]
		cp := make([]byte, 80)
		copy(cp, slice)
		out = append(out, cp)
	}
	return out, nil
}

// GenesisHashHex returns display hex of genesis block id from first journal record.
func (j *HeaderJournal) GenesisHashHex() (string, error) {
	h80, err := j.ReadHeaderAt(0)
	if err != nil {
		return "", err
	}
	return pow.BlockHashHex(h80), nil
}

// TipHeight is Count()-1.
func (j *HeaderJournal) TipHeight() (int64, error) {
	if j != nil {
		if tip := j.cachedTip.Load(); tip >= 0 {
			return tip, nil
		}
		if tip, _, ok := j.TipSnapshotNoWait(); ok {
			j.cachedTip.Store(tip)
			j.cachedCount.Store(tip + 1)
			return tip, nil
		}
	}
	c, err := j.Count()
	if err != nil {
		return 0, err
	}
	return c - 1, nil
}

// TipSnapshotNoWait returns the live in-memory tip height and hash without
// blocking: it only takes the segment read lock when it is free. ok is false
// when the lock is busy or the layout has no in-memory manifest, and callers
// fall back to their on-disk view. The dashboard uses this because
// headers/manifest.json is flushed lazily, so a disk-only reader trailed the
// real tip by 1-2 blocks for up to a minute after every new block (live:
// Overview tip flickering 6403018 → 6403016 → 6403018 while peers already
// showed the new height).
func (j *HeaderJournal) TipSnapshotNoWait() (tip int64, hashHex string, ok bool) {
	if j == nil || j.seg == nil {
		return -1, "", false
	}
	if !j.seg.mu.TryRLock() {
		return -1, "", false
	}
	tip = j.seg.manifest.TipHeight
	hashHex = j.seg.manifest.TipHashHex
	j.seg.mu.RUnlock()
	if tip < 0 {
		return -1, "", false
	}
	return tip, hashHex, true
}

// BestBlockHashHex returns display hex of tip hash.
func (j *HeaderJournal) BestBlockHashHex() (string, error) {
	if j.seg != nil {
		j.seg.mu.RLock()
		h := j.seg.manifest.TipHashHex
		j.seg.mu.RUnlock()
		if h != "" {
			return h, nil
		}
	}
	tip, err := j.LastTipHash()
	if err != nil {
		return "", err
	}
	// display reverse of internal LE
	var rev [32]byte
	for i := 0; i < 32; i++ {
		rev[i] = tip[31-i]
	}
	return fmt.Sprintf("%x", rev), nil
}

// Path returns the backing monolith path or headers/manifest.json for segment layout.
func (j *HeaderJournal) Path() string {
	if j == nil {
		return ""
	}
	if j.seg != nil {
		return headerManifestPath(j.chainDir)
	}
	return j.path
}

// ReadHeadersThrough returns a contiguous snapshot of raw headers from height 0 through through (inclusive).
// The slice length is (through+1)*80. The journal mutex is held for the duration of the read so the view
// is consistent with a single on-disk size (no torn records mid-append).
func (j *HeaderJournal) ReadHeadersThrough(through int64) ([]byte, error) {
	if through < 0 {
		return nil, fmt.Errorf("negative through height %d", through)
	}
	if j.seg != nil {
		return j.seg.readHeadersThrough(through)
	}
	need := (through + 1) * 80
	j.mu.RLock()
	defer j.mu.RUnlock()
	st, err := os.Stat(j.path)
	if err != nil {
		return nil, err
	}
	if st.Size()%80 != 0 {
		return nil, fmt.Errorf("corrupt header journal size %d", st.Size())
	}
	if need > st.Size() {
		return nil, fmt.Errorf("height %d beyond journal (size %d bytes)", through, st.Size())
	}
	f, err := os.Open(j.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, need)
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// ReadHeaderAt returns the 80-byte header at chain height (0 = genesis).
func (j *HeaderJournal) ReadHeaderAt(height int64) ([]byte, error) {
	if j.seg != nil {
		return j.seg.readAt(height)
	}
	if height < 0 {
		return nil, fmt.Errorf("negative height %d", height)
	}
	if buf, ok := j.headerFromWindow(height); ok {
		return buf, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if buf, ok := j.headerFromWindowLocked(height); ok {
		return buf, nil
	}
	if err := j.loadHeaderWindowLocked(height); err != nil {
		return nil, err
	}
	buf, ok := j.headerFromWindowLocked(height)
	if !ok {
		return nil, fmt.Errorf("height %d out of range", height)
	}
	return buf, nil
}

func (j *HeaderJournal) headerFromWindow(height int64) ([]byte, bool) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.headerFromWindowLocked(height)
}

func (j *HeaderJournal) headerFromWindowLocked(height int64) ([]byte, bool) {
	if len(j.winBytes) < 80 || height < j.winStart {
		return nil, false
	}
	off := int(height-j.winStart) * 80
	if off+80 > len(j.winBytes) {
		return nil, false
	}
	buf := make([]byte, 80)
	copy(buf, j.winBytes[off:off+80])
	return buf, true
}

func (j *HeaderJournal) loadHeaderWindowLocked(height int64) error {
	start := (height / headerReadWindowHeights) * headerReadWindowHeights
	off := start * 80
	f, err := os.Open(j.path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if off+80 > st.Size() {
		return fmt.Errorf("height %d out of range (size %d)", height, st.Size())
	}
	want := int64(headerReadWindowHeights) * 80
	remain := st.Size() - off
	if remain < want {
		want = remain
	}
	buf := make([]byte, want)
	n, err := f.ReadAt(buf, off)
	if err != nil && err != io.EOF {
		return err
	}
	if n < 80 {
		return fmt.Errorf("height %d short read", height)
	}
	j.winStart = start
	j.winBytes = buf[:n/80*80]
	return nil
}

// BlockLocatorEntry preserves the local height of a locator hash.  Outbound
// header sync keeps these entries with the request so a reply can connect to a
// deep common ancestor without scanning millions of headers or relying on the
// near-tip hash cache.
type BlockLocatorEntry struct {
	Hash   [32]byte
	Height int64
}

// BuildBlockLocator returns a Bitcoin-style block locator (newest first), up to max entries (max 101).
// Uses TipHeight + ReadHeaderAt only (no full-journal ReadAll) so IBD getheaders stays responsive
// once the header tip is hundreds of thousands high.
func (j *HeaderJournal) BuildBlockLocator(max int) ([][32]byte, error) {
	tip, err := j.TipHeight()
	if err != nil {
		return nil, err
	}
	return j.BuildBlockLocatorFromHeight(tip, max)
}

// BuildBlockLocatorEntries returns locator hashes together with their local heights.
func (j *HeaderJournal) BuildBlockLocatorEntries(max int) ([]BlockLocatorEntry, error) {
	tip, err := j.TipHeight()
	if err != nil {
		return nil, err
	}
	return j.BuildBlockLocatorEntriesFromHeight(tip, max)
}

// BuildBlockLocatorFromHeight returns a block locator from fromHeight down toward genesis (newest first).
func (j *HeaderJournal) BuildBlockLocatorFromHeight(fromHeight int64, max int) ([][32]byte, error) {
	entries, err := j.BuildBlockLocatorEntriesFromHeight(fromHeight, max)
	if err != nil {
		return nil, err
	}
	out := make([][32]byte, len(entries))
	for i := range entries {
		out[i] = entries[i].Hash
	}
	return out, nil
}

// BuildBlockLocatorEntriesFromHeight is BuildBlockLocatorFromHeight with local
// height metadata retained for request-aware reply validation.
func (j *HeaderJournal) BuildBlockLocatorEntriesFromHeight(fromHeight int64, max int) ([]BlockLocatorEntry, error) {
	if max < 1 || max > 101 {
		max = 101
	}
	tipH, err := j.TipHeight()
	if err != nil {
		return nil, err
	}
	if tipH < 0 {
		return nil, fmt.Errorf("empty chain")
	}
	if fromHeight > tipH {
		fromHeight = tipH
	}
	if fromHeight < 0 {
		fromHeight = 0
	}
	curH := fromHeight
	step := int64(1)
	var out []BlockLocatorEntry
	for len(out) < max {
		buf, err := j.ReadHeaderAt(curH)
		if err != nil {
			return nil, err
		}
		out = append(out, BlockLocatorEntry{Hash: pow.BlockHashLE(buf), Height: curH})
		if curH == 0 {
			break
		}
		next := curH - step
		if next < 0 {
			next = 0
		}
		curH = next
		if len(out) > 10 {
			step *= 2
		}
	}
	return out, nil
}

// HeightByBlockHashLE returns the height of hashLE if it is genesis or within
// headerHashLookupLookback of the tip. Deeper lookups used to scan every header
// on disk (live: unknown invs hashed 6.3M mainnet headers and froze getheaders).
func (j *HeaderJournal) HeightByBlockHashLE(hashLE [32]byte) (int64, error) {
	if j == nil {
		return -1, fmt.Errorf("nil journal")
	}
	if h, ok := j.hashCache.heightOf(hashLE); ok {
		return h, nil
	}
	j.warmHashCacheNearTip(headerHashLookupLookback)
	if h, ok := j.hashCache.heightOf(hashLE); ok {
		return h, nil
	}
	if g, err := j.HashAt(0); err == nil && g == hashLE {
		return 0, nil
	}
	return -1, fmt.Errorf("block hash not in header journal")
}

// HeightsForHashes returns the chain height of each block id in want.
// HeightByBlockHashLE only answers genesis and the recent tip. The first
// repair lookup indexes every header once. Later lookups are map reads, so a
// chainstate that is missing coins does not rehash the header chain per block.
// Hashes that are not in the journal are left out of the result.
func (j *HeaderJournal) HeightsForHashes(want map[[32]byte]struct{}) (map[[32]byte]int64, error) {
	found := make(map[[32]byte]int64, len(want))
	if j == nil || len(want) == 0 {
		return found, nil
	}
	if err := j.ensureHeaderHeightIndex(); err != nil {
		return nil, err
	}
	for id := range want {
		if h, ok := j.lookupHeaderHeight(id); ok {
			found[id] = h
		}
	}
	return found, nil
}

// HeightForHash is the single-id form of HeightsForHashes.
func (j *HeaderJournal) HeightForHash(id [32]byte) (int64, bool, error) {
	if j == nil {
		return 0, false, fmt.Errorf("nil journal")
	}
	if err := j.ensureHeaderHeightIndex(); err != nil {
		return 0, false, err
	}
	h, ok := j.lookupHeaderHeight(id)
	return h, ok, nil
}

func (j *HeaderJournal) ensureHeaderHeightIndex() error {
	tip, err := j.TipHeight()
	if err != nil {
		return err
	}
	x := &j.heightIdx
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.built && x.through >= tip {
		return nil
	}
	from := int64(0)
	var emit func([32]byte, int64)
	if !x.built {
		x.reset(tip + 1)
		emit = x.appendUnsorted
	} else {
		from = x.through + 1
		emit = x.addTail
	}
	var last int64
	if j.seg != nil {
		last, err = j.scanSegmentHashes(from, tip, emit)
	} else {
		last, err = j.scanMonolithHashes(from, emit)
	}
	if !x.built {
		x.sortBase()
		x.built = true
		x.through = -1
	} else {
		x.maybeMergeTail()
	}
	if last >= 0 {
		x.through = last
	}
	return err
}

// lookupHeaderHeight answers from the built index. Prefix hits are confirmed
// against the stored header so a crafted id sharing 8 bytes with a real block
// cannot resolve to that block's height.
func (j *HeaderJournal) lookupHeaderHeight(id [32]byte) (int64, bool) {
	x := &j.heightIdx
	x.mu.Lock()
	if h, ok := x.tail[id]; ok {
		x.mu.Unlock()
		return h, true
	}
	cands := x.prefixCandidates(id)
	x.mu.Unlock()
	for _, h := range cands {
		h80, err := j.ReadHeaderAt(h)
		if err == nil && pow.BlockHashLE(h80) == id {
			return h, true
		}
	}
	return -1, false
}

func (j *HeaderJournal) trimHeaderHeightIndex(inclusive int64) {
	x := &j.heightIdx
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.built {
		return
	}
	if inclusive < 0 {
		x.reset(0)
		x.built = false
		x.through = 0
		return
	}
	if x.through <= inclusive {
		return
	}
	x.dropAbove(inclusive)
	x.through = inclusive
}

// RewindGeneration changes whenever TruncateToHeight runs. Caches derived from
// header heights compare it around their reads instead of trusting callers to
// invalidate them on every rewind path.
func (j *HeaderJournal) RewindGeneration() uint64 {
	if j == nil {
		return 0
	}
	return j.rewindGen.Load()
}

// ForEachHeader streams raw 80-byte headers for heights from..through in
// order using sequential file reads. h80 is only valid during fn.
func (j *HeaderJournal) ForEachHeader(from, through int64, fn func(height int64, h80 []byte) error) error {
	if j == nil {
		return fmt.Errorf("nil header journal")
	}
	if from < 0 {
		from = 0
	}
	if through < from {
		return nil
	}
	var last int64
	var err error
	if j.seg != nil {
		last, err = j.streamSegmentHeaders(from, through, fn)
	} else {
		last, err = j.streamMonolithHeaders(from, through, fn)
	}
	if err != nil {
		return err
	}
	if last < through {
		return fmt.Errorf("header journal ends at height %d, before %d", last, through)
	}
	return nil
}

func indexingBootStatus(h, tip int64) {
	if tip > 100000 && h%200000 == 0 && !BootIsReady() {
		SetBootStatus(BootStatus{
			Stage:      "utxo",
			File:       UtxoChainstateDirName,
			Detail:     fmt.Sprintf("Recovering chainstate · indexing header heights %d/%d", h, tip),
			ItemsDone:  uint64(h),
			ItemsTotal: uint64(tip),
			Ready:      false,
		})
	}
}

func (j *HeaderJournal) scanMonolithHashes(from int64, emit func([32]byte, int64)) (int64, error) {
	tip := int64(-1)
	if st, err := os.Stat(j.path); err == nil {
		tip = st.Size()/80 - 1
	}
	return j.streamMonolithHeaders(from, -1, func(h int64, h80 []byte) error {
		emit(pow.BlockHashLE(h80), h)
		indexingBootStatus(h, tip)
		return nil
	})
}

// streamMonolithHeaders reads headers.bin from height from through through
// (through < 0: to end of file). Returns the last height delivered.
func (j *HeaderJournal) streamMonolithHeaders(from, through int64, fn func(int64, []byte) error) (int64, error) {
	f, err := os.Open(j.path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if st.Size()%80 != 0 {
		return 0, fmt.Errorf("corrupt header journal size %d", st.Size())
	}
	if from < 0 {
		from = 0
	}
	if from*80 > st.Size() {
		return from - 1, nil
	}
	if _, err := f.Seek(from*80, io.SeekStart); err != nil {
		return 0, err
	}
	buf := make([]byte, 80*2000)
	height := from
	last := from - 1
	for {
		n, rerr := io.ReadFull(f, buf)
		if n < 80 && rerr != nil {
			if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
				return last, nil
			}
			return last, rerr
		}
		for off := 0; off+80 <= n; off += 80 {
			if through >= 0 && height > through {
				return last, nil
			}
			if err := fn(height, buf[off:off+80]); err != nil {
				return last, err
			}
			last = height
			height++
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			return last, nil
		}
		if rerr != nil {
			return last, rerr
		}
	}
}

func (j *HeaderJournal) scanSegmentHashes(from, tip int64, emit func([32]byte, int64)) (int64, error) {
	if j.seg == nil {
		return 0, nil
	}
	return j.streamSegmentHeaders(from, tip, func(h int64, h80 []byte) error {
		emit(pow.BlockHashLE(h80), h)
		indexingBootStatus(h, tip)
		return nil
	})
}

// streamSegmentHeaders reads segment files from height from through through.
// Returns the last height delivered.
func (j *HeaderJournal) streamSegmentHeaders(from, through int64, fn func(int64, []byte) error) (int64, error) {
	l := j.seg
	if l == nil {
		return 0, nil
	}
	l.mu.RLock()
	segSize := int64(l.manifest.SegmentSize)
	l.mu.RUnlock()
	if segSize <= 0 {
		segSize = HeaderSegmentSize
	}
	if from < 0 {
		from = 0
	}
	last := from - 1
	if through < from {
		return last, nil
	}
	buf := make([]byte, 80)
	start := (from / segSize) * segSize
	for ; start <= through; start += segSize {
		f, err := os.Open(l.segmentPath(start))
		if err != nil {
			if os.IsNotExist(err) {
				return last, fmt.Errorf("missing header segment from height %d", start)
			}
			return last, err
		}
		first := start
		if from > first {
			if _, err := f.Seek((from-start)*80, io.SeekStart); err != nil {
				_ = f.Close()
				return last, err
			}
			first = from
		}
		end := start + segSize - 1
		if end > through {
			end = through
		}
		br := bufio.NewReaderSize(f, 1<<20)
		for h := first; h <= end; h++ {
			if _, err := io.ReadFull(br, buf); err != nil {
				_ = f.Close()
				return last, err
			}
			if err := fn(h, buf); err != nil {
				_ = f.Close()
				return last, err
			}
			last = h
		}
		_ = f.Close()
	}
	return last, nil
}

// TruncateToHeight removes headers above inclusiveHeight, keeping records 0..inclusiveHeight.
func (j *HeaderJournal) TruncateToHeight(inclusiveHeight int64) error {
	j.rewindGen.Add(1)
	defer j.rewindGen.Add(1)
	// Heights above the cut get different block ids after the next append.
	j.InvalidateHashCache()
	if j.seg != nil {
		if err := j.seg.truncateTo(inclusiveHeight); err != nil {
			return err
		}
		j.refreshCountCache()
		j.noteSegmentTipTime()
		j.trimHeaderHeightIndex(inclusiveHeight)
		return nil
	}
	if inclusiveHeight < 0 {
		return fmt.Errorf("negative truncate height %d", inclusiveHeight)
	}
	wantSize := (inclusiveHeight + 1) * 80
	j.mu.Lock()
	defer j.mu.Unlock()
	st, err := os.Stat(j.path)
	if err != nil {
		return err
	}
	if st.Size()%80 != 0 {
		return fmt.Errorf("corrupt header journal size %d", st.Size())
	}
	if st.Size() == wantSize {
		j.trimHeaderHeightIndex(inclusiveHeight)
		return nil
	}
	if st.Size() < wantSize {
		return fmt.Errorf("truncate height %d beyond journal tip %d", inclusiveHeight, st.Size()/80-1)
	}
	f, err := os.OpenFile(j.path, os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Truncate(wantSize); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	j.winStart = 0
	j.winBytes = nil
	j.reconcileCountCacheLocked()
	j.trimHeaderHeightIndex(inclusiveHeight)
	return nil
}

// HeightByDisplayHash returns the chain height whose block hash matches display hex (case-insensitive), or an error if not found.
func (j *HeaderJournal) HeightByDisplayHash(displayHex string) (int64, error) {
	displayHex = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(displayHex), "0x"))
	if len(displayHex) != 64 {
		return -1, fmt.Errorf("block hash must be 64 hex chars")
	}
	raw, err := hex.DecodeString(displayHex)
	if err != nil || len(raw) != 32 {
		return -1, fmt.Errorf("block hash must be 64 hex chars")
	}
	var le [32]byte
	for i := 0; i < 32; i++ {
		le[i] = raw[31-i]
	}
	if h, err := j.HeightByBlockHashLE(le); err == nil {
		return h, nil
	}
	// Older blocks: the whole-chain index, built once. The previous fallback
	// rehashed headers from genesis on every call, so mempool prevout checks
	// and gettxout/getrawtransaction on old coins cost seconds each.
	h, ok, err := j.HeightForHash(le)
	if err != nil {
		return -1, err
	}
	if !ok {
		return -1, fmt.Errorf("block not in header journal")
	}
	return h, nil
}
