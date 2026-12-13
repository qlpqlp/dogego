// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"dogego/wire"
)

// HeaderAuxJournal stores serialized CAuxPow blobs parallel to headers.bin (one length-prefixed record per height).
//
// Readers (getheaders serving, backfill snapshots) take mu for reading only, so
// dozens of peers asking for AuxPoW headers at once do not queue behind each
// other. The offsets index file is persisted lazily (see
// scheduleOffsetIndexPersistLocked): rewriting the whole 50 MB index under mu
// on every appended header stalled every P2P read loop that was serving
// getheaders, and with them the inv/headers announcements of the next blocks.
type HeaderAuxJournal struct {
	path    string
	mu      sync.RWMutex
	offsets []int64

	// idxGen bumps whenever existing offsets change (patch, truncate, rebuild)
	// so an in-flight background index write of an older snapshot is discarded.
	idxGen      uint64
	idxDirty    bool
	idxLastSave time.Time
	idxSaving   atomic.Bool
}

// OpenHeaderAuxJournal opens or creates headers_aux.bin. headerCount is the current headers.bin record count;
// missing aux records are padded with empty entries so heights stay aligned.
func OpenHeaderAuxJournal(path string, headerCount int64) (*HeaderAuxJournal, error) {
	// Start the lazy index clock at open: padding/appends right after open never
	// block on a 50 MB index rewrite; FlushOffsetIndex (shutdown) or the next
	// window persists them, and the loader tail-scans anything unflushed.
	a := &HeaderAuxJournal{path: path, idxLastSave: time.Now()}
	if err := a.rebuildOffsets(); err != nil {
		if repaired, rerr := repairHeaderAuxTornTail(path); rerr == nil && repaired {
			fmt.Fprintf(os.Stderr, "DogeGo: repaired torn headers_aux.bin tail\n")
			if err2 := a.rebuildOffsets(); err2 != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}
	if headerCount > int64(len(a.offsets)) {
		if err := a.padToCount(headerCount); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// repairHeaderAuxTornTail truncates a force-killed partial aux record at EOF (crash during AppendEntries).
func repairHeaderAuxTornTail(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	size := st.Size()
	if size == 0 {
		return false, nil
	}
	var lastGoodEnd int64
	_, _ = scanAuxRecords(f, 0, size, func(startPos, recordLen int64) bool {
		lastGoodEnd = startPos + recordLen
		return true
	})
	_ = f.Close()
	if lastGoodEnd >= size || lastGoodEnd <= 0 {
		return false, nil
	}
	if err := os.Truncate(path, lastGoodEnd); err != nil {
		return false, err
	}
	return true, nil
}

// RecordCount returns the number of aux records (equals aligned header count after pad).
func (a *HeaderAuxJournal) RecordCount() int64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return int64(len(a.offsets))
}

func (a *HeaderAuxJournal) rebuildOffsets() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := os.Stat(a.path)
	if err != nil {
		if os.IsNotExist(err) {
			a.offsets = nil
			return nil
		}
		return err
	}
	if st.Size() == 0 {
		a.offsets = nil
		return nil
	}
	SetBootStatus(BootStatus{
		Stage:      "headers_aux",
		File:       filepath.Base(a.path),
		BytesTotal: st.Size(),
		Detail:     "Opening merge-mined aux index",
	})
	if a.tryLoadOffsetIndex(st.Size()) {
		SetBootStatus(BootStatus{
			Stage:      "headers_aux",
			File:       filepath.Base(a.path),
			BytesDone:  st.Size(),
			BytesTotal: st.Size(),
			ItemsDone:  uint64(len(a.offsets)),
			ItemsTotal: uint64(len(a.offsets)),
			Detail:     "Header aux index loaded",
		})
		return nil
	}
	return a.rebuildOffsetsStream(st.Size())
}

func (a *HeaderAuxJournal) padToCount(n int64) error {
	if a == nil || n < 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	missing := n - int64(len(a.offsets))
	if missing <= 0 {
		return nil
	}
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	// An empty aux record is CompactSize(0), exactly one zero byte. Write large
	// batches and fsync once. The old appendLocked loop opened, wrote, and fsynced
	// once per missing height; filling ~3M records blocked startup/P2P for hours.
	const padChunk = 1 << 20
	zeros := make([]byte, padChunk)
	pos := st.Size()
	for missing > 0 {
		writeN := int64(len(zeros))
		if missing < writeN {
			writeN = missing
		}
		nw, werr := f.Write(zeros[:int(writeN)])
		if werr != nil {
			return werr
		}
		if int64(nw) != writeN {
			return io.ErrShortWrite
		}
		for i := int64(0); i < writeN; i++ {
			a.offsets = append(a.offsets, pos+i)
		}
		pos += writeN
		missing -= writeN
	}
	if err := f.Sync(); err != nil {
		return err
	}
	a.scheduleOffsetIndexPersistLocked()
	return nil
}

// AppendEntries appends one aux record per header (nil or empty = no aux data at this height).
func (a *HeaderAuxJournal) AppendEntries(blobs [][]byte) error {
	if len(blobs) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	base := st.Size()
	var batch bytes.Buffer
	newOffs := make([]int64, 0, len(blobs))
	pos := base
	for _, blob := range blobs {
		newOffs = append(newOffs, pos)
		var rec bytes.Buffer
		if len(blob) == 0 {
			if err := wire.WriteCompactSize(&rec, 0); err != nil {
				return err
			}
		} else {
			if err := wire.WriteCompactSize(&rec, uint64(len(blob))); err != nil {
				return err
			}
			if _, err := rec.Write(blob); err != nil {
				return err
			}
		}
		b := rec.Bytes()
		if _, err := batch.Write(b); err != nil {
			return err
		}
		pos += int64(len(b))
	}
	if _, err := f.Write(batch.Bytes()); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	a.offsets = append(a.offsets, newOffs...)
	a.scheduleOffsetIndexPersistLocked()
	return nil
}

// DecodeAuxRecordAt decodes auxpow bytes at height from a SnapshotForBackfill buffer.
func DecodeAuxRecordAt(data []byte, offsets []int64, height int64) ([]byte, error) {
	if height < 0 || height >= int64(len(offsets)) {
		return nil, fmt.Errorf("header aux height %d out of snapshot range (records %d)", height, len(offsets))
	}
	return decodeAuxRecord(data, offsets[height])
}

func decodeAuxRecord(data []byte, pos int64) ([]byte, error) {
	if pos < 0 || pos >= int64(len(data)) {
		return nil, fmt.Errorf("header aux offset %d out of range (file %d bytes)", pos, len(data))
	}
	r := bytes.NewReader(data[pos:])
	n, err := wire.ReadCompactSize(r)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	skip := int(pos) + len(data[pos:]) - r.Len()
	if skip+int(n) > len(data) {
		return nil, fmt.Errorf("header aux truncated at offset %d", pos)
	}
	return append([]byte(nil), data[skip:skip+int(n)]...), nil
}

// SnapshotForBackfill returns one aux file read and height offsets (for batched decode in a height range).
// The mutex covers only the offset copy. headers_aux.bin is about 1.6GB at height 3.3M; holding
// a.mu across that read blocked EnsureRecordCount, which header append calls under the chain
// write lock, so getheaders froze until the read finished.
func (a *HeaderAuxJournal) SnapshotForBackfill() ([]byte, []int64, error) {
	a.mu.RLock()
	if len(a.offsets) == 0 {
		a.mu.RUnlock()
		return nil, nil, nil
	}
	path := a.path
	offs := make([]int64, len(a.offsets))
	copy(offs, a.offsets)
	a.mu.RUnlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return data, offs, nil
}

// AuxRangeSnapshot holds the on-disk bytes for aux records in [From, Through] only.
// headers_aux.bin is ~3.6 GB at mainnet height 6.4M; reading the whole file to validate
// or backfill a 2048-height window put multiple GB on the Go heap per caller.
type AuxRangeSnapshot struct {
	From    int64
	Through int64
	base    int64   // file offset of data[0]
	offs    []int64 // absolute file offsets for heights From..Through
	data    []byte
}

// Blob returns the auxpow bytes at height (nil when the slot is empty).
func (s *AuxRangeSnapshot) Blob(height int64) ([]byte, error) {
	if s == nil || height < s.From || height > s.Through {
		return nil, fmt.Errorf("header aux height %d outside snapshot %d..%d", height, s.From, s.Through)
	}
	return decodeAuxRecord(s.data, s.offs[height-s.From]-s.base)
}

// SnapshotRange reads only the bytes that back aux records [from, through] (inclusive).
// through is clamped to the last record; from > last record yields an empty snapshot.
// The mutex covers only the offset copy, never the file read.
func (a *HeaderAuxJournal) SnapshotRange(from, through int64) (*AuxRangeSnapshot, error) {
	if from < 0 {
		from = 0
	}
	a.mu.RLock()
	n := int64(len(a.offsets))
	if n == 0 || from >= n || through < from {
		a.mu.RUnlock()
		return &AuxRangeSnapshot{From: from, Through: from - 1}, nil
	}
	if through >= n {
		through = n - 1
	}
	path := a.path
	offs := make([]int64, through-from+1)
	copy(offs, a.offsets[from:through+1])
	var end int64
	hasNext := through+1 < n
	if hasNext {
		end = a.offsets[through+1]
	}
	a.mu.RUnlock()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !hasNext {
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		end = st.Size()
	}
	base := offs[0]
	if end < base {
		return nil, fmt.Errorf("header aux corrupt span %d..%d", from, through)
	}
	data := make([]byte, end-base)
	if len(data) > 0 {
		if _, err := f.ReadAt(data, base); err != nil && err != io.EOF {
			return nil, err
		}
	}
	return &AuxRangeSnapshot{From: from, Through: through, base: base, offs: offs, data: data}, nil
}

// LoadAllRecords reads the full aux journal into memory (one file read; used for batched backfill).
func (a *HeaderAuxJournal) LoadAllRecords() ([][]byte, error) {
	a.mu.RLock()
	if len(a.offsets) == 0 {
		a.mu.RUnlock()
		return nil, nil
	}
	path := a.path
	offs := make([]int64, len(a.offsets))
	copy(offs, a.offsets)
	a.mu.RUnlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, len(offs))
	for i, pos := range offs {
		blob, err := decodeAuxRecord(data, pos)
		if err != nil {
			return nil, fmt.Errorf("height %d: %w", i, err)
		}
		out[i] = blob
	}
	return out, nil
}

// recordByteRange returns the on-disk span for one aux record (no full-file read).
func (a *HeaderAuxJournal) recordByteRange(height int64) (start, length int64, err error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if height < 0 || height >= int64(len(a.offsets)) {
		return 0, 0, fmt.Errorf("header aux height %d out of range (records %d)", height, len(a.offsets))
	}
	start = a.offsets[height]
	var end int64
	if int(height)+1 < len(a.offsets) {
		end = a.offsets[height+1]
	} else {
		st, statErr := os.Stat(a.path)
		if statErr != nil {
			return 0, 0, statErr
		}
		end = st.Size()
	}
	if end < start {
		return 0, 0, fmt.Errorf("header aux corrupt span at height %d", height)
	}
	return start, end - start, nil
}

// ReadAt returns the serialized auxpow bytes at height, or nil if none was stored.
func (a *HeaderAuxJournal) ReadAt(height int64) ([]byte, error) {
	start, length, err := a.recordByteRange(height)
	if err != nil {
		return nil, err
	}
	if length == 0 {
		return nil, nil
	}
	f, err := os.Open(a.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, length)
	if _, err := f.ReadAt(buf, start); err != nil {
		return nil, err
	}
	return decodeAuxRecord(buf, 0)
}

// EnsureRecordCount pads or truncates aux records so len(offsets) equals header journal Count().
func (a *HeaderAuxJournal) EnsureRecordCount(headerCount int64) error {
	if a == nil || headerCount < 0 {
		return nil
	}
	a.mu.RLock()
	cur := int64(len(a.offsets))
	a.mu.RUnlock()
	if cur < headerCount {
		return a.padToCount(headerCount)
	}
	if cur > headerCount {
		if headerCount == 0 {
			return a.TruncateToHeight(-1)
		}
		return a.TruncateToHeight(headerCount - 1)
	}
	return nil
}

// TruncateToHeight removes aux records above inclusiveHeight (must match header journal reorg).
func (a *HeaderAuxJournal) TruncateToHeight(inclusiveHeight int64) error {
	if inclusiveHeight < -1 {
		return fmt.Errorf("negative truncate height %d", inclusiveHeight)
	}
	want := inclusiveHeight + 1
	a.mu.Lock()
	defer a.mu.Unlock()
	if int64(len(a.offsets)) <= want {
		// Aux can lag headers.bin during IBD (backfill fills later). Rewinding the main
		// journal above the aux tip does not require growing or failing aux truncate.
		return nil
	}
	if want == 0 {
		if err := os.Remove(a.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		_ = os.Remove(auxIndexPath(a.path))
		a.offsets = nil
		a.idxGen++
		a.idxDirty = false
		return nil
	}
	// In-place truncate: headers_aux.bin can be multi-GB; the old ReadFile+WriteFile of the
	// whole file under a.mu (and the header chain write lock) froze every header append.
	cut := a.offsets[want]
	st, err := os.Stat(a.path)
	if err != nil {
		return err
	}
	if cut > st.Size() {
		return fmt.Errorf("header aux corrupt offset at height %d", want)
	}
	f, err := os.OpenFile(a.path, os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Truncate(cut); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	a.offsets = a.offsets[:want]
	a.idxGen++
	a.persistOffsetIndexLocked()
	return nil
}
