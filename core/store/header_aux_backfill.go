// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"dogego/pow"
	"dogego/wire"
)

// RewriteAll replaces the entire aux journal with one length-prefixed record per height (0..len(records)-1).
func (a *HeaderAuxJournal) RewriteAll(records [][]byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	tmp := a.path + ".rewrite"
	var file bytes.Buffer
	var offs []int64
	for _, blob := range records {
		offs = append(offs, int64(file.Len()))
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
		if _, err := file.Write(rec.Bytes()); err != nil {
			return err
		}
	}
	if err := os.WriteFile(tmp, file.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return err
	}
	a.offsets = offs
	a.idxGen++
	a.persistOffsetIndexLocked()
	return nil
}

const (
	// AuxBackfillScanWindow is the max height span a catch-up aux scan may walk.
	// Deep body IBD must skip this work: scanning 0..contiguous does raw.Get on every
	// aux-era body and starves block download.
	AuxBackfillScanWindow = 2048
)

// AuxBackfillRangeForTip returns a short [from, through] window near the header tip.
// skip is true while bodies still lag headers by more than AuxBackfillScanWindow.
func AuxBackfillRangeForTip(headerTip, contiguous int64) (from, through int64, skip bool) {
	if headerTip < 0 {
		return 0, -1, true
	}
	if contiguous >= 0 && headerTip-contiguous > AuxBackfillScanWindow {
		return 0, -1, true
	}
	through = headerTip
	from = through - AuxBackfillScanWindow
	if from < 0 {
		from = 0
	}
	return from, through, false
}

// BackfillAuxFromRawBlocks fills empty auxpow slots from stored raw block files (headers must already be in the journal).
// Returns the number of heights where aux data was newly written.
func BackfillAuxFromRawBlocks(j *HeaderJournal, aux *HeaderAuxJournal, raw *RawBlockStore) (int, error) {
	if j == nil || aux == nil || raw == nil {
		return 0, fmt.Errorf("backfill: nil journal, aux, or raw store")
	}
	tip, err := j.TipHeight()
	if err != nil {
		return 0, err
	}
	return BackfillAuxThroughHeight(j, aux, raw, tip)
}

// BackfillAuxThroughHeight fills empty auxpow slots for heights [0, through] inclusive.
func BackfillAuxThroughHeight(j *HeaderJournal, aux *HeaderAuxJournal, raw *RawBlockStore, through int64) (int, error) {
	return BackfillAuxRange(j, aux, raw, 0, through)
}

// BackfillAuxRange fills empty auxpow slots for heights [from, through] inclusive (one aux file read).
func BackfillAuxRange(j *HeaderJournal, aux *HeaderAuxJournal, raw *RawBlockStore, from, through int64) (int, error) {
	if j == nil || aux == nil || raw == nil {
		return 0, fmt.Errorf("backfill: nil journal, aux, or raw store")
	}
	tip, err := j.TipHeight()
	if err != nil {
		return 0, err
	}
	if through < 0 {
		return 0, nil
	}
	if through > tip {
		through = tip
	}
	if from < 0 {
		from = 0
	}
	if from > through {
		return 0, nil
	}
	want := tip + 1
	if err := aux.EnsureRecordCount(want); err != nil {
		return 0, err
	}
	// Only the bytes backing from..through are read (the full file is multi-GB on mainnet).
	auxSnap, err := aux.SnapshotRange(from, through)
	if err != nil {
		return 0, err
	}
	replace := make(map[int64][]byte)
	filled := 0
	for h := from; h <= through; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			return filled, err
		}
		if !wire.HeaderHasAuxPowVersion(h80) {
			continue
		}
		if blob, err := auxSnap.Blob(h); err != nil {
			return filled, fmt.Errorf("height %d: %w", h, err)
		} else if len(blob) > 0 {
			continue
		}
		hash := pow.BlockHashLE(h80)
		blockRaw, err := raw.Get(hash)
		if err != nil {
			continue
		}
		blob, ok, err := wire.ExtractAuxPowBytesFromBlock(blockRaw)
		if err != nil {
			return filled, fmt.Errorf("height %d: %w", h, err)
		}
		if !ok {
			continue
		}
		replace[h] = blob
		filled++
	}
	if filled == 0 {
		return 0, nil
	}
	if from == 0 && through == tip && tip <= patchAuxInlineMaxTip {
		records, err := aux.LoadAllRecords()
		if err != nil {
			return 0, err
		}
		if int64(len(records)) != want {
			return 0, fmt.Errorf("backfill: aux records %d != header count %d", len(records), want)
		}
		for h, blob := range replace {
			records[h] = blob
		}
		if err := aux.RewriteAll(records); err != nil {
			return 0, err
		}
		return filled, nil
	}
	if err := aux.rewriteRecordsRange(from, through, replace); err != nil {
		return 0, err
	}
	return filled, nil
}

// rewriteRecordsThrough re-encodes heights [0, through] (optionally replaced) and keeps the tail unchanged.
func (a *HeaderAuxJournal) rewriteRecordsThrough(through int64, replace map[int64][]byte) error {
	return a.rewriteRecordsRange(0, through, replace)
}

// rewriteRecordsRange re-encodes heights [from, through] (optionally replaced) and keeps the rest unchanged.
func (a *HeaderAuxJournal) rewriteRecordsRange(from, through int64, replace map[int64][]byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := len(a.offsets)
	if from < 0 {
		from = 0
	}
	if through < from || through >= int64(n) {
		return fmt.Errorf("rewrite aux range %d..%d out of range (records %d)", from, through, n)
	}
	if handled, err := a.rewriteTailInPlaceLocked(from, through, replace); handled {
		return err
	}
	data, err := os.ReadFile(a.path)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	newOffs := make([]int64, 0, n)
	if from > 0 {
		headEnd := a.offsets[from]
		if _, err := out.Write(data[:headEnd]); err != nil {
			return err
		}
		for h := int64(0); h < from; h++ {
			newOffs = append(newOffs, a.offsets[h])
		}
	}
	for h := from; h <= through; h++ {
		newOffs = append(newOffs, int64(out.Len()))
		if blob, ok := replace[h]; ok {
			enc, err := encodeAuxRecord(blob)
			if err != nil {
				return err
			}
			if _, err := out.Write(enc); err != nil {
				return err
			}
			continue
		}
		start := a.offsets[h]
		_, end, err := auxRecordBounds(data, start)
		if err != nil {
			return fmt.Errorf("height %d: %w", h, err)
		}
		if _, err := out.Write(data[start:end]); err != nil {
			return err
		}
	}
	if int(through) < n-1 {
		oldTail := a.offsets[through+1]
		tailBase := int64(out.Len())
		if _, err := out.Write(data[oldTail:]); err != nil {
			return err
		}
		for i := int(through) + 1; i < n; i++ {
			newOffs = append(newOffs, tailBase+a.offsets[i]-oldTail)
		}
	}
	tmp := a.path + ".rewrite"
	if err := os.WriteFile(tmp, out.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return err
	}
	a.offsets = newOffs
	a.idxGen++
	a.persistOffsetIndexLocked()
	return nil
}

// rewriteAuxTailMaxBytes bounds the in-place range rewrite; a larger span (deep patch of an
// old height) falls back to the full temp-file rewrite.
const rewriteAuxTailMaxBytes = 64 << 20

// rewriteTailInPlaceLocked re-encodes heights [from, through] by reading and writing only
// the bytes from offsets[from] to EOF. A near-tip backfill window of 2048 heights is ~1 MB,
// while the full-file path read and rewrote the whole multi-GB journal. Caller holds a.mu.
// handled=false means the caller must use the full-file path.
func (a *HeaderAuxJournal) rewriteTailInPlaceLocked(from, through int64, replace map[int64][]byte) (handled bool, err error) {
	n := len(a.offsets)
	if from <= 0 || n == 0 || from >= int64(n) {
		return false, nil
	}
	f, err := os.OpenFile(a.path, os.O_RDWR, 0o600)
	if err != nil {
		return false, nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, nil
	}
	start := a.offsets[from]
	if start < 0 || start > st.Size() || st.Size()-start > rewriteAuxTailMaxBytes {
		return false, nil
	}
	tail := make([]byte, st.Size()-start)
	if len(tail) > 0 {
		if _, err := f.ReadAt(tail, start); err != nil {
			return false, nil
		}
	}
	// Offsets relative to the tail buffer.
	rel := func(h int64) int64 { return a.offsets[h] - start }
	var out bytes.Buffer
	newOffs := make([]int64, 0, n)
	newOffs = append(newOffs, a.offsets[:from]...)
	for h := from; h <= through; h++ {
		newOffs = append(newOffs, start+int64(out.Len()))
		if blob, ok := replace[h]; ok {
			enc, err := encodeAuxRecord(blob)
			if err != nil {
				return true, err
			}
			out.Write(enc)
			continue
		}
		s, e, err := auxRecordBounds(tail, rel(h))
		if err != nil {
			return true, fmt.Errorf("height %d: %w", h, err)
		}
		out.Write(tail[s:e])
	}
	if int(through) < n-1 {
		oldTail := rel(through + 1)
		if oldTail < 0 || oldTail > int64(len(tail)) {
			return true, fmt.Errorf("aux tail offset %d out of range", oldTail)
		}
		tailBase := start + int64(out.Len())
		out.Write(tail[oldTail:])
		for i := int(through) + 1; i < n; i++ {
			newOffs = append(newOffs, tailBase+rel(int64(i))-oldTail)
		}
	}
	if _, err := f.WriteAt(out.Bytes(), start); err != nil {
		return true, err
	}
	if newEnd := start + int64(out.Len()); newEnd < st.Size() {
		if err := f.Truncate(newEnd); err != nil {
			return true, err
		}
	}
	if err := f.Sync(); err != nil {
		return true, err
	}
	a.offsets = newOffs
	a.idxGen++
	a.persistOffsetIndexLocked()
	return true, nil
}

// AuxJournalPath returns the conventional path under chain datadir.
func AuxJournalPath(chainDataDir string) string {
	return filepath.Join(chainDataDir, "headers_aux.bin")
}

// RecoverHeaderAuxJournal rebuilds headers_aux.bin with empty records aligned to headerCount
// when the on-disk index is corrupt (e.g. after an older rebuildOffsets bug). The prior file
// is renamed to path+".corrupt" when present. Call BackfillAuxFromRawBlocks afterward to refill auxpow.
func RecoverHeaderAuxJournal(path string, headerCount int64) (*HeaderAuxJournal, error) {
	if headerCount < 0 {
		return nil, fmt.Errorf("recover header aux: negative count %d", headerCount)
	}
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		backup := path + ".corrupt"
		_ = os.Remove(backup)
		if err := os.Rename(path, backup); err != nil {
			return nil, fmt.Errorf("recover header aux: backup: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	const chunkRecords = 1 << 20 // 1 Mi empty slots per write
	buf := make([]byte, chunkRecords)
	for written := int64(0); written < headerCount; {
		n := headerCount - written
		if n > chunkRecords {
			n = chunkRecords
		}
		if _, err := f.Write(buf[:n]); err != nil {
			_ = f.Close()
			return nil, err
		}
		written += n
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return OpenHeaderAuxJournal(path, headerCount)
}
