// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/pow"
)

// HeaderSegmentSize matches P2P MAX_HEADERS_RESULTS - one atomic segment file per batch.
const HeaderSegmentSize = 2000

const (
	headerLayoutDir      = "headers"
	headerSegmentSubdir  = "seg"
	headerManifestName   = "manifest.json"
	headerLayoutSegments = "segments"
)

type headerManifest struct {
	Version     int    `json:"version"`
	SegmentSize int    `json:"segment_size"`
	TipHeight   int64  `json:"tip_height"`
	TipHashHex  string `json:"tip_hash_hex"`
}

// headerSegmentLayout stores headers as fixed-size segment files (like rawblocks/ per block).
type headerSegmentLayout struct {
	chainDir string
	segDir   string
	mu       sync.RWMutex
	manifest headerManifest
	// tipUnix is the tip header nTime, published for the dashboard without a file read.
	tipUnix atomic.Int64
	// segCache avoids reopening the same segment file on every ReadHeaderAt (MTP uses up to 11 reads/block).
	// It holds several segments: a single slot thrashed during IBD because every sync lane,
	// the contiguous walker and the connect frontier read at different heights, turning each
	// 80-byte lookup into a 160 KiB os.ReadFile (measured 223us vs 0.6us on a hit).
	segCacheMu   sync.Mutex
	segCache     map[int64][]byte
	segCacheUsed map[int64]uint64
	segCacheTick uint64
}

// headerSegCacheSegments is how many header segments stay resident.
// 64 * HeaderSegmentSize * 80 B = 10 MiB, enough to cover the whole IBD download window
// plus the connect frontier without evicting one lane's segment for another's.
const headerSegCacheSegments = 64

func headerManifestPath(chainDir string) string {
	return filepath.Join(chainDir, headerLayoutDir, headerManifestName)
}

func openHeaderSegmentLayout(chainDir string) (*headerSegmentLayout, error) {
	segDir := filepath.Join(chainDir, headerLayoutDir, headerSegmentSubdir)
	if err := os.MkdirAll(segDir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(headerManifestPath(chainDir) + ".tmp")
	l := &headerSegmentLayout{chainDir: chainDir, segDir: segDir}
	mp := headerManifestPath(chainDir)
	b, err := os.ReadFile(mp)
	if err != nil {
		if os.IsNotExist(err) {
			l.manifest = headerManifest{Version: 1, SegmentSize: HeaderSegmentSize, TipHeight: -1}
			return l, nil
		}
		return nil, err
	}
	m, decErr := decodeHeaderManifest(b)
	if decErr != nil {
		rebuilt, rerr := l.manifestFromSegments()
		if rerr != nil {
			return nil, fmt.Errorf("header manifest: %w", decErr)
		}
		l.manifest = rebuilt
		fmt.Fprintf(os.Stderr, "DogeGo: header manifest was unreadable (%v); rebuilt tip %d from header segment files\n", decErr, rebuilt.TipHeight)
		if err := l.saveManifestLocked(); err != nil {
			fmt.Fprintf(os.Stderr, "DogeGo: could not rewrite header manifest: %v\n", err)
		}
	} else {
		l.manifest = m
		if l.manifest.SegmentSize <= 0 {
			l.manifest.SegmentSize = HeaderSegmentSize
		}
		if !headerManifestBytesClean(b) {
			fmt.Fprintf(os.Stderr, "DogeGo: rewrote header manifest after stripping torn bytes (tip %d)\n", l.manifest.TipHeight)
			if err := l.saveManifestLocked(); err != nil {
				fmt.Fprintf(os.Stderr, "DogeGo: could not rewrite header manifest: %v\n", err)
			}
		}
	}
	if err := l.repairSegmentTailsOnOpen(); err != nil {
		return nil, err
	}
	return l, nil
}

// repairSegmentTailsOnOpen drops torn trailing bytes in the tip segment (force-kill during append)
// and reconciles manifest TipHeight with the actual byte size of the tip segment on disk.
func (l *headerSegmentLayout) repairSegmentTailsOnOpen() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.manifest.TipHeight < 0 {
		return nil
	}
	segSize := int64(l.manifest.SegmentSize)
	segStart := (l.manifest.TipHeight / segSize) * segSize
	path := l.segmentPath(segStart)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	size := int64(len(data))
	keep := (size / 80) * 80
	wantBytes := (l.manifest.TipHeight - segStart + 1) * 80
	if wantBytes > 0 && keep > wantBytes {
		keep = wantBytes
	}
	if size != keep {
		if keep > 0 {
			if err := atomicWriteFileStall(path, data[:keep], 0o600, stallAfterHeaderSegTmpWrite); err != nil {
				return err
			}
		} else {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	newTip := segStart + keep/80 - 1
	if newTip < 0 {
		l.manifest.TipHeight = -1
		l.manifest.TipHashHex = ""
		_ = SaveHeaderSyncCheckpoint(l.chainDir, HeaderSyncCheckpoint{
			Layout:      headerLayoutSegments,
			TipHeight:   -1,
			HeaderCount: 0,
			TipHashHex:  "",
		})
		return l.saveManifestLocked()
	} else if newTip < l.manifest.TipHeight {
		l.manifest.TipHeight = newTip
		h80, err := l.readAtUnlocked(newTip)
		if err != nil {
			return err
		}
		l.manifest.TipHashHex = pow.BlockHashHex(h80)
		_ = SaveHeaderSyncCheckpoint(l.chainDir, HeaderSyncCheckpoint{
			Layout:      headerLayoutSegments,
			TipHeight:   l.manifest.TipHeight,
			HeaderCount: l.manifest.TipHeight + 1,
			TipHashHex:  l.manifest.TipHashHex,
		})
		return l.saveManifestLocked()
	}
	return nil
}

func (l *headerSegmentLayout) segmentPath(startHeight int64) string {
	return filepath.Join(l.segDir, fmt.Sprintf("%010d.bin", startHeight))
}

// manifestFromSegments rebuilds the tip from header segment files already on disk.
// It does not invent headers. A missing or short segment ends the contiguous chain.
func (l *headerSegmentLayout) manifestFromSegments() (headerManifest, error) {
	m := headerManifest{Version: 1, SegmentSize: HeaderSegmentSize, TipHeight: -1}
	segSize := int64(HeaderSegmentSize)
	var tipPath string
	var tipOff int64
	for start := int64(0); ; start += segSize {
		path := l.segmentPath(start)
		st, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				break
			}
			return m, err
		}
		n := st.Size() / 80
		if n <= 0 {
			break
		}
		if n > segSize {
			n = segSize
		}
		m.TipHeight = start + n - 1
		tipPath = path
		tipOff = (n - 1) * 80
		if n < segSize {
			break
		}
	}
	if tipPath == "" {
		return m, nil
	}
	f, err := os.Open(tipPath)
	if err != nil {
		return m, nil
	}
	defer f.Close()
	buf := make([]byte, 80)
	if _, err := f.ReadAt(buf, tipOff); err == nil {
		m.TipHashHex = pow.BlockHashHex(buf)
	}
	return m, nil
}

func (l *headerSegmentLayout) heightByHashLE(hashLE [32]byte) (int64, error) {
	if m, ok := readSegmentManifestFile(l.chainDir); ok {
		return l.heightByHashLEThrough(m.TipHeight, hashLE)
	}
	l.mu.RLock()
	tip := l.manifest.TipHeight
	l.mu.RUnlock()
	return l.heightByHashLEThrough(tip, hashLE)
}

func (l *headerSegmentLayout) heightByHashLEThrough(tip int64, hashLE [32]byte) (int64, error) {
	if tip < 0 {
		return -1, fmt.Errorf("block hash not in header journal")
	}
	segSize := int64(HeaderSegmentSize)
	// Tip→genesis: locators and tip lookups hit near the end of the chain first.
	segStart := (tip / segSize) * segSize
	for segStart >= 0 {
		path := l.segmentPath(segStart)
		b, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				if segStart == 0 {
					break
				}
				segStart -= segSize
				continue
			}
			return -1, err
		}
		maxH := segStart + int64(len(b)/80) - 1
		if maxH > tip {
			maxH = tip
		}
		for h := maxH; h >= segStart; h-- {
			off := int((h - segStart) * 80)
			if off+80 > len(b) {
				continue
			}
			if pow.BlockHashLE(b[off:off+80]) == hashLE {
				return h, nil
			}
		}
		if segStart == 0 {
			break
		}
		segStart -= segSize
	}
	return -1, fmt.Errorf("block hash not in header journal")
}

func (l *headerSegmentLayout) readAllHeaders() ([][]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.manifest.TipHeight < 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(l.segDir)
	if err != nil {
		return nil, err
	}
	type segFile struct {
		start int64
		name  string
	}
	var segs []segFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".bin") || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		var start int64
		if _, err := fmt.Sscanf(e.Name(), "%010d.bin", &start); err != nil {
			continue
		}
		segs = append(segs, segFile{start: start, name: e.Name()})
	}
	for i := 0; i < len(segs); i++ {
		for j := i + 1; j < len(segs); j++ {
			if segs[j].start < segs[i].start {
				segs[i], segs[j] = segs[j], segs[i]
			}
		}
	}
	var out [][]byte
	for _, s := range segs {
		b, err := os.ReadFile(filepath.Join(l.segDir, s.name))
		if err != nil {
			return nil, err
		}
		for i := 0; i+80 <= len(b); i += 80 {
			cp := make([]byte, 80)
			copy(cp, b[i:i+80])
			out = append(out, cp)
		}
	}
	return out, nil
}

// readHeadersThrough returns raw header bytes for heights 0..through without loading the full journal.
func (l *headerSegmentLayout) readHeadersThrough(through int64) ([]byte, error) {
	if through < 0 {
		return nil, fmt.Errorf("negative through height %d", through)
	}
	l.mu.RLock()
	tip := l.manifest.TipHeight
	segSize := int64(l.manifest.SegmentSize)
	if segSize <= 0 {
		segSize = HeaderSegmentSize
	}
	l.mu.RUnlock()
	if tip >= 0 && through > tip {
		return nil, fmt.Errorf("height %d beyond journal tip %d", through, tip)
	}
	buf := make([]byte, (through+1)*80)
	for segStart := int64(0); segStart <= through; segStart += segSize {
		b, err := os.ReadFile(l.segmentPath(segStart))
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fmt.Errorf("missing header segment from height %d", segStart)
			}
			return nil, err
		}
		for i := 0; i+80 <= len(b); i += 80 {
			h := segStart + int64(i/80)
			if h > through {
				break
			}
			copy(buf[h*80:(h+1)*80], b[i:i+80])
		}
	}
	return buf, nil
}

func (l *headerSegmentLayout) countLocked() int64 {
	if l.manifest.TipHeight < 0 {
		return 0
	}
	return l.manifest.TipHeight + 1
}

func (l *headerSegmentLayout) recordCount() int64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.countLocked()
}

func (l *headerSegmentLayout) tipHeightLocked() int64 {
	return l.manifest.TipHeight
}

// reloadManifestFromDisk refreshes in-memory tip from headers/manifest.json (dashboard/RPC while sync appends).
func (l *headerSegmentLayout) reloadManifestFromDisk() error {
	mp := headerManifestPath(l.chainDir)
	b, err := os.ReadFile(mp)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	m, err := decodeHeaderManifest(b)
	if err != nil {
		return fmt.Errorf("header manifest: %w", err)
	}
	if m.SegmentSize <= 0 {
		m.SegmentSize = HeaderSegmentSize
	}
	l.mu.Lock()
	l.manifest = m
	l.mu.Unlock()
	return nil
}

func (l *headerSegmentLayout) saveManifestLocked() error {
	if l.manifest.SegmentSize <= 0 {
		l.manifest.SegmentSize = HeaderSegmentSize
	}
	b, err := json.Marshal(l.manifest)
	if err != nil {
		return err
	}
	mp := headerManifestPath(l.chainDir)
	return atomicWriteFile(mp, b, 0o600)
}

func (l *headerSegmentLayout) writeGenesis(genesis80 []byte) error {
	if len(genesis80) != 80 {
		return fmt.Errorf("genesis header must be 80 bytes")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.countLocked() > 0 {
		return nil
	}
	path := l.segmentPath(0)
	if err := atomicWriteFileStall(path, genesis80, 0o600, stallAfterHeaderSegTmpWrite); err != nil {
		return err
	}
	l.invalidateSegCache()
	l.manifest.TipHeight = 0
	l.manifest.TipHashHex = pow.BlockHashHex(genesis80)
	if n := headerTimeUnix(genesis80); n > 0 {
		l.tipUnix.Store(n)
	}
	if err := l.saveManifestLocked(); err != nil {
		_ = l.reloadManifestFromDisk()
		return err
	}
	return SaveHeaderSyncCheckpoint(l.chainDir, HeaderSyncCheckpoint{
		Layout: headerLayoutSegments, TipHeight: 0, HeaderCount: 1, TipHashHex: l.manifest.TipHashHex,
	})
}

func (l *headerSegmentLayout) appendBatch(buf []byte) error {
	if len(buf) == 0 || len(buf)%80 != 0 {
		return fmt.Errorf("bad header batch size %d", len(buf))
	}
	l.mu.Lock()
	if l.countLocked() == 0 {
		l.mu.Unlock()
		if err := l.writeGenesis(buf[:80]); err != nil {
			return err
		}
		l.mu.Lock()
		buf = buf[80:]
		if len(buf) == 0 {
			l.mu.Unlock()
			return nil
		}
	}
	if l.manifest.TipHeight >= 0 && l.manifest.TipHashHex != "" && len(buf) >= 80 {
		firstHash := pow.BlockHashHex(buf[:80])
		if strings.EqualFold(firstHash, l.manifest.TipHashHex) {
			l.mu.Unlock()
			return fmt.Errorf("appendBatch: first header is identical to current tip %s (duplicate header)", l.manifest.TipHashHex)
		}
	}
	off := 0
	for off < len(buf) {
		nextH := l.manifest.TipHeight + 1
		segStart := (nextH / int64(l.manifest.SegmentSize)) * int64(l.manifest.SegmentSize)
		posInSeg := int(nextH - segStart)
		room := (l.manifest.SegmentSize - posInSeg) * 80
		if room <= 0 {
			l.mu.Unlock()
			return fmt.Errorf("segment math: height %d", nextH)
		}
		chunk := len(buf) - off
		if chunk > room {
			chunk = room
		}
		path := l.segmentPath(segStart)
		var existing []byte
		if posInSeg > 0 {
			var err error
			existing, err = os.ReadFile(path)
			if err != nil {
				l.mu.Unlock()
				return err
			}
			if len(existing) < posInSeg*80 {
				// Manifest tip is past the bytes on disk. Clamp and ask the
				// caller to retry getheaders instead of freezing recovery.
				l.clampTipToReadableLocked()
				l.mu.Unlock()
				return fmt.Errorf("segment %d too short: have %d want %d; retry getheaders", segStart, len(existing), posInSeg*80)
			}
			if len(existing) > posInSeg*80 {
				existing = existing[:posInSeg*80]
			}
		}
		out := append(append([]byte(nil), existing...), buf[off:off+chunk]...)
		expected := l.manifest.TipHeight
		// Release across the stall-prone write so TipHeight/Count (RPC) are not
		// parked behind antivirus/Windows. The live segment is replaced only
		// after re-lock if the tip is still expected, so a second peer cannot
		// publish a stale tail and leave TipHeight one header past the file
		// (live: short read at 6423386, recovery stopped, tip frozen ~14h).
		l.mu.Unlock()
		staging := fmt.Sprintf("%s.%d.%d.tmp", path, os.Getpid(), time.Now().UnixNano())
		var writeErr error
		if stallAfterHeaderSegTmpWrite > 0 {
			// Crash tests watch path.tmp. That writer replaces the live file
			// before we can re-check the tip, so it stays on the stall hook only.
			_ = os.Remove(staging)
			writeErr = atomicWriteFileStall(path, out, 0o600, stallAfterHeaderSegTmpWrite)
		} else if err := os.WriteFile(staging, out, 0o600); err != nil {
			writeErr = err
		}
		if testBeforeSegmentRelock != nil && stallAfterHeaderSegTmpWrite == 0 {
			testBeforeSegmentRelock()
		}
		l.mu.Lock()
		if writeErr != nil {
			_ = os.Remove(staging)
			l.mu.Unlock()
			return writeErr
		}
		if stallAfterHeaderSegTmpWrite == 0 {
			if l.manifest.TipHeight != expected {
				_ = os.Remove(staging)
				l.mu.Unlock()
				return fmt.Errorf("header segment tip moved during append; retry getheaders")
			}
			if err := commitStagedSegment(staging, path); err != nil {
				_ = os.Remove(staging)
				l.mu.Unlock()
				return err
			}
		} else if l.manifest.TipHeight != expected {
			l.mu.Unlock()
			return fmt.Errorf("header segment tip moved during append; retry getheaders")
		}
		// Refresh only the segment just written. Dropping the whole cache here evicted
		// every sync lane's segment on each header batch and put IBD back on disk reads.
		l.segCachePut(segStart, out)
		off += chunk
		nHdr := chunk / 80
		l.manifest.TipHeight += int64(nHdr)
	}
	tipH80, err := l.readAtUnlocked(l.manifest.TipHeight)
	if err != nil {
		l.invalidateSegCache()
		tipH80, err = l.readAtUnlocked(l.manifest.TipHeight)
	}
	if err != nil {
		// Do not leave TipHeight past the bytes. That short read used to abort
		// background header recovery as non-recoverable.
		l.clampTipToReadableLocked()
		l.mu.Unlock()
		return err
	}
	l.manifest.TipHashHex = pow.BlockHashHex(tipH80)
	if n := headerTimeUnix(tipH80); n > 0 {
		l.tipUnix.Store(n)
	}
	cp := HeaderSyncCheckpoint{
		Layout:      headerLayoutSegments,
		TipHeight:   l.manifest.TipHeight,
		HeaderCount: l.countLocked(),
		TipHashHex:  l.manifest.TipHashHex,
	}
	chainDir := l.chainDir
	if err := l.saveManifestLocked(); err != nil {
		_ = l.reloadManifestFromDisk()
		l.mu.Unlock()
		return err
	}
	l.mu.Unlock()
	return SaveHeaderSyncCheckpoint(chainDir, cp)
}

// commitStagedSegment replaces path with a fully written staging file.
// The caller holds the segment lock and has already checked the tip.
func commitStagedSegment(staging, path string) error {
	if err := os.Rename(staging, path); err == nil {
		return nil
	}
	_ = os.Remove(path)
	if err := os.Rename(staging, path); err == nil {
		return nil
	}
	data, err := os.ReadFile(staging)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Remove(staging)
}

// clampTipToReadableLocked lowers manifest tip to the last complete header in
// the tip segment. Caller holds l.mu. A failed append used to leave the
// in-memory tip one height past the file, and every later getheaders died on
// "segment short read" until the process was restarted.
func (l *headerSegmentLayout) clampTipToReadableLocked() {
	if l == nil || l.manifest.TipHeight < 0 {
		return
	}
	segSize := int64(l.manifest.SegmentSize)
	if segSize <= 0 {
		segSize = HeaderSegmentSize
	}
	segStart := (l.manifest.TipHeight / segSize) * segSize
	data, err := os.ReadFile(l.segmentPath(segStart))
	if err != nil {
		return
	}
	n := len(data) / 80
	if n <= 0 {
		return
	}
	readable := segStart + int64(n) - 1
	if readable >= l.manifest.TipHeight {
		return
	}
	l.manifest.TipHeight = readable
	l.manifest.TipHashHex = pow.BlockHashHex(data[(n-1)*80 : n*80])
	l.invalidateSegCache()
	_ = l.saveManifestLocked()
	_ = SaveHeaderSyncCheckpoint(l.chainDir, HeaderSyncCheckpoint{
		Layout:      headerLayoutSegments,
		TipHeight:   l.manifest.TipHeight,
		HeaderCount: l.countLocked(),
		TipHashHex:  l.manifest.TipHashHex,
	})
}

func (l *headerSegmentLayout) readAt(height int64) ([]byte, error) {
	if height < 0 {
		return nil, fmt.Errorf("negative height %d", height)
	}
	l.mu.RLock()
	tip := l.manifest.TipHeight
	l.mu.RUnlock()
	if height > tip {
		// Rare: another writer appended. One disk read, not every IBD claim height.
		if m, ok := readSegmentManifestFile(l.chainDir); ok {
			tip = m.TipHeight
		}
	}
	if height > tip {
		return nil, fmt.Errorf("height %d out of range (tip %d)", height, tip)
	}
	buf, err := l.readAtUnlocked(height)
	if err == nil || !segmentShortRead(err) {
		return buf, err
	}
	// In-memory tip walked past the segment file. Clamp and either serve the
	// height or report it out of range so getheaders can extend the real tip.
	l.mu.Lock()
	l.clampTipToReadableLocked()
	tip = l.manifest.TipHeight
	l.mu.Unlock()
	if height > tip {
		return nil, fmt.Errorf("height %d out of range (tip %d)", height, tip)
	}
	return l.readAtUnlocked(height)
}

func segmentShortRead(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "short read") || strings.Contains(s, "too short")
}

func (l *headerSegmentLayout) truncateTo(inclusiveHeight int64) error {
	if inclusiveHeight < 0 {
		return fmt.Errorf("negative truncate height %d", inclusiveHeight)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.manifest.TipHeight <= inclusiveHeight {
		return nil
	}
	oldTip := l.manifest.TipHeight
	segSize := int64(l.manifest.SegmentSize)
	if segSize <= 0 {
		segSize = HeaderSegmentSize
	}
	keepStart := (inclusiveHeight / segSize) * segSize
	// Named deletes only: listing every headers/seg file on NTFS can take a minute
	// and races dedicated getheaders against a still-corrupt tip (live: rewind to
	// 6383644 then getheaders at 6383645 / peer EOF).
	for start := keepStart + segSize; start <= oldTip; start += segSize {
		_ = os.Remove(l.segmentPath(start))
	}
	lastPath := l.segmentPath(keepStart)
	wantBytes := int((inclusiveHeight - keepStart + 1) * 80)
	data, err := os.ReadFile(lastPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(data) > wantBytes {
		data = data[:wantBytes]
		if err := atomicWriteFileStall(lastPath, data, 0o600, stallAfterHeaderSegTmpWrite); err != nil {
			return err
		}
	}
	// Drop the cached untruncated tail before hashing the new tip. Reading the
	// old buffer first left manifest tip_hash_hex on the discarded header
	// (live: rewind to 6383644 kept 6383645's hash in the locator).
	l.invalidateSegCache()
	h80, err := l.readAtUnlocked(inclusiveHeight)
	if err != nil {
		return err
	}
	l.manifest.TipHeight = inclusiveHeight
	l.manifest.TipHashHex = pow.BlockHashHex(h80)
	if n := headerTimeUnix(h80); n > 0 {
		l.tipUnix.Store(n)
	} else {
		l.tipUnix.Store(0)
	}
	if err := l.saveManifestLocked(); err != nil {
		_ = l.reloadManifestFromDisk()
		return err
	}
	return SaveHeaderSyncCheckpoint(l.chainDir, HeaderSyncCheckpoint{
		Layout:      headerLayoutSegments,
		TipHeight:   inclusiveHeight,
		HeaderCount: inclusiveHeight + 1,
		TipHashHex:  l.manifest.TipHashHex,
	})
}

func (l *headerSegmentLayout) invalidateSegCache() {
	l.segCacheMu.Lock()
	l.segCache = nil
	l.segCacheUsed = nil
	l.segCacheMu.Unlock()
}

// segCacheGet returns the cached segment bytes when they cover end.
// A short hit means the tip segment grew since it was cached, so the caller re-reads.
func (l *headerSegmentLayout) segCacheGet(segStart int64, end int) ([]byte, bool) {
	l.segCacheMu.Lock()
	defer l.segCacheMu.Unlock()
	data, ok := l.segCache[segStart]
	if !ok || len(data) < end {
		return nil, false
	}
	l.segCacheTick++
	l.segCacheUsed[segStart] = l.segCacheTick
	buf := make([]byte, 80)
	copy(buf, data[end-80:end])
	return buf, true
}

// segCachePut stores a segment, evicting the least recently used one when full.
func (l *headerSegmentLayout) segCachePut(segStart int64, data []byte) {
	l.segCacheMu.Lock()
	defer l.segCacheMu.Unlock()
	if l.segCache == nil {
		l.segCache = make(map[int64][]byte, headerSegCacheSegments)
		l.segCacheUsed = make(map[int64]uint64, headerSegCacheSegments)
	}
	if _, exists := l.segCache[segStart]; !exists && len(l.segCache) >= headerSegCacheSegments {
		oldest := int64(-1)
		oldestTick := uint64(0)
		for start, tick := range l.segCacheUsed {
			if oldest < 0 || tick < oldestTick {
				oldest, oldestTick = start, tick
			}
		}
		if oldest >= 0 {
			delete(l.segCache, oldest)
			delete(l.segCacheUsed, oldest)
		}
	}
	if prev, ok := l.segCache[segStart]; ok && len(prev) > len(data) {
		// A reader that opened the file before this append finished must not
		// put the shorter bytes back. Truncate clears the cache first.
		l.segCacheUsed[segStart] = l.segCacheTick
		return
	}
	l.segCacheTick++
	l.segCache[segStart] = data
	l.segCacheUsed[segStart] = l.segCacheTick
}

func (l *headerSegmentLayout) readAtUnlocked(height int64) ([]byte, error) {
	segStart := (height / int64(l.manifest.SegmentSize)) * int64(l.manifest.SegmentSize)
	posInSeg := int(height - segStart)
	off := posInSeg * 80
	end := off + 80

	if buf, ok := l.segCacheGet(segStart, end); ok {
		return buf, nil
	}

	path := l.segmentPath(segStart)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < end {
		return nil, fmt.Errorf("segment %d short read at height %d", segStart, height)
	}
	l.segCachePut(segStart, data)
	buf := make([]byte, 80)
	copy(buf, data[off:end])
	return buf, nil
}

func (l *headerSegmentLayout) purgeStaleTemps() (int, error) {
	entries, err := os.ReadDir(l.segDir)
	if err != nil {
		return 0, err
	}
	var n int
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			if err := os.Remove(filepath.Join(l.segDir, e.Name())); err == nil {
				n++
			}
		}
	}
	return n, nil
}

func (l *headerSegmentLayout) repairFromCheckpoint() error {
	cp, err := LoadHeaderSyncCheckpoint(l.chainDir)
	if err != nil || cp.Layout != headerLayoutSegments || cp.TipHeight < 0 {
		return err
	}
	l.mu.RLock()
	diskTip := l.manifest.TipHeight
	diskHash := l.manifest.TipHashHex
	l.mu.RUnlock()
	if diskTip <= cp.TipHeight {
		return nil
	}
	gap := diskTip - cp.TipHeight
	// Checkpoint is only for a torn tail write (one or two segments). A headers_sync.json
	// that is hundreds of thousands of headers behind is stale, not a crash window
	// (live: tip 6383936 rewind to 371336 deleted the mainnet header journal on restart).
	if gap > HeaderSegmentSize*2 {
		fmt.Fprintf(os.Stderr, "DogeGo: ignoring stale headers_sync.json tip %d (%d headers behind on-disk tip %d); keeping the on-disk chain\n",
			cp.TipHeight, gap, diskTip)
		return SaveHeaderSyncCheckpoint(l.chainDir, HeaderSyncCheckpoint{
			Layout:      headerLayoutSegments,
			TipHeight:   diskTip,
			HeaderCount: diskTip + 1,
			TipHashHex:  diskHash,
		})
	}
	return l.truncateTo(cp.TipHeight)
}

// migrateMonolithToSegments copies headers.bin into segment files and renames the monolith to .legacy.
func migrateMonolithToSegments(chainDir, monolithPath string) (*headerSegmentLayout, error) {
	f, err := os.Open(monolithPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size()%80 != 0 {
		return nil, fmt.Errorf("headers.bin size %d not aligned", st.Size())
	}
	l, err := openHeaderSegmentLayout(chainDir)
	if err != nil {
		return nil, err
	}
	if n, _ := l.purgeStaleTemps(); n > 0 {
		fmt.Fprintf(os.Stderr, "DogeGo: removed %d stale header segment .tmp file(s)\n", n)
	}
	buf := make([]byte, HeaderSegmentSize*80)
	var total int64
	for {
		n, rerr := io.ReadFull(f, buf)
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			if n == 0 {
				break
			}
			if n%80 != 0 {
				return nil, fmt.Errorf("partial header record at end of headers.bin")
			}
			if err := l.appendBatch(buf[:n]); err != nil {
				return nil, err
			}
			total += int64(n / 80)
			break
		}
		if rerr != nil {
			return nil, rerr
		}
		if err := l.appendBatch(buf); err != nil {
			return nil, err
		}
		total += HeaderSegmentSize
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	legacy := monolithPath + ".legacy"
	if err := os.Rename(monolithPath, legacy); err != nil {
		return nil, fmt.Errorf("migrate headers: rename legacy: %w", err)
	}
	fmt.Fprintf(os.Stderr, "DogeGo: migrated %d header(s) from headers.bin to %s/ (monolith → %s)\n",
		total, headerLayoutDir, filepath.Base(legacy))
	return l, nil
}
