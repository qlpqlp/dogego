// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHeaderAuxJournalRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	blob := []byte{0x01, 0x02, 0x03}
	if err := a.AppendEntries([][]byte{nil, blob, nil}); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 3 {
		t.Fatalf("count %d", a.RecordCount())
	}
	got, err := a.ReadAt(1)
	if err != nil || string(got) != string(blob) {
		t.Fatalf("read: %q err=%v", got, err)
	}
	empty, err := a.ReadAt(0)
	if err != nil || empty != nil {
		t.Fatalf("height 0 aux: %v err=%v", empty, err)
	}
	if err := a.TruncateToHeight(0); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 1 {
		t.Fatalf("after truncate %d", a.RecordCount())
	}
}

func TestHeaderAuxJournalReopenAfterManyAppends(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	const n = 2000
	blobs := make([][]byte, n)
	for i := range blobs {
		if i%7 == 1 {
			blobs[i] = []byte{byte(i), byte(i >> 8), 0xab}
		}
	}
	if err := a.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	a2, err := OpenHeaderAuxJournal(path, int64(n))
	if err != nil {
		t.Fatal(err)
	}
	if a2.RecordCount() != int64(n) {
		t.Fatalf("reopen count %d want %d", a2.RecordCount(), n)
	}
	got, err := a2.ReadAt(43)
	if err != nil || len(got) != 3 || got[0] != 43 {
		t.Fatalf("read 43: %v err=%v", got, err)
	}
}

func TestHeaderAuxTruncateWhenShorterThanHeaders(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 100 {
		t.Fatalf("count %d", a.RecordCount())
	}
	// Main journal rewound to height 500 while aux only has 100 records - must not error.
	if err := a.TruncateToHeight(500); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 100 {
		t.Fatalf("after truncate above tip: count %d", a.RecordCount())
	}
	if err := a.TruncateToHeight(50); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 51 {
		t.Fatalf("after truncate down: count %d", a.RecordCount())
	}
}

func TestHeaderAuxEnsureRecordCountPadsAndTruncates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.EnsureRecordCount(10); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 10 {
		t.Fatalf("pad count %d", a.RecordCount())
	}
	if err := a.EnsureRecordCount(3); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 3 {
		t.Fatalf("truncate count %d", a.RecordCount())
	}
}

func TestHeaderAuxJournalPadToHeaders(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 3)
	if err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 3 {
		t.Fatalf("padded count %d", a.RecordCount())
	}
}

func TestHeaderAuxJournalLargeEmptyPadIsAligned(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	const count int64 = 200_000
	a, err := OpenHeaderAuxJournal(path, count)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.RecordCount(); got != count {
		t.Fatalf("padded count %d want %d", got, count)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// CompactSize(0) is one byte per empty height.
	if st.Size() != count {
		t.Fatalf("file size %d want %d", st.Size(), count)
	}
	reopened, err := OpenHeaderAuxJournal(path, count)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.RecordCount(); got != count {
		t.Fatalf("reopened count %d want %d", got, count)
	}
}

func TestHeaderAuxOffsetIndexSkipsFullRescan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	blobs := make([][]byte, 64)
	for i := range blobs {
		blobs[i] = []byte{byte(i), 0x11, 0x22}
	}
	if err := a.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	a.FlushOffsetIndex()
	if _, err := os.Stat(path + ".idx"); err != nil {
		t.Fatalf("expected aux offset index: %v", err)
	}
	b, err := OpenHeaderAuxJournal(path, 64)
	if err != nil {
		t.Fatal(err)
	}
	if b.RecordCount() != 64 {
		t.Fatalf("reopen via idx count %d", b.RecordCount())
	}
	got, err := b.ReadAt(7)
	if err != nil || len(got) != 3 || got[0] != 7 {
		t.Fatalf("read via idx: %v %v", got, err)
	}
}

func TestHeaderAuxOffsetIndexIncrementalTailCatchup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	blobs := make([][]byte, 40)
	for i := range blobs {
		blobs[i] = []byte{byte(i), 0xaa, 0xbb}
	}
	if err := a.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	a.FlushOffsetIndex()
	// Copy the valid 40-record index aside
	idxPath := path + ".idx"
	idxBytes, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}

	// Append 20 more records to the journal
	extra := make([][]byte, 20)
	for i := range extra {
		extra[i] = []byte{byte(40 + i), 0xcc, 0xdd}
	}
	if err := a.AppendEntries(extra); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 60 {
		t.Fatalf("expected 60 records, got %d", a.RecordCount())
	}

	// Overwrite the index with the older 40-record index to simulate startup after un-flushed append
	if err := os.WriteFile(idxPath, idxBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Reopening must catch up via incremental tail scan and reconcile to all 60 records
	reopened, err := OpenHeaderAuxJournal(path, 60)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.RecordCount() != 60 {
		t.Fatalf("expected 60 records after tail catchup, got %d", reopened.RecordCount())
	}
	rec39, err := reopened.ReadAt(39)
	if err != nil || len(rec39) != 3 || rec39[0] != 39 {
		t.Fatalf("rec 39 mismatch: %v %v", rec39, err)
	}
	rec59, err := reopened.ReadAt(59)
	if err != nil || len(rec59) != 3 || rec59[0] != 59 {
		t.Fatalf("rec 59 mismatch: %v %v", rec59, err)
	}
}

func TestHeaderAuxOffsetIndexTruncationCatchup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	blobs := make([][]byte, 50)
	for i := range blobs {
		blobs[i] = []byte{byte(i), 0x12, 0x34}
	}
	if err := a.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	a.FlushOffsetIndex()
	idxPath := path + ".idx"
	idxBytes, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}

	// Truncate journal to 30 records
	if err := a.TruncateToHeight(29); err != nil {
		t.Fatal(err)
	}
	if a.RecordCount() != 30 {
		t.Fatalf("expected 30 records, got %d", a.RecordCount())
	}

	// Overwrite index with the 50-record index (simulating crash before index truncate)
	if err := os.WriteFile(idxPath, idxBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Reopen should detect auxSize < indexedSize, find matching boundary, and truncate in memory
	reopened, err := OpenHeaderAuxJournal(path, 30)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.RecordCount() != 30 {
		t.Fatalf("expected 30 records after reorg truncation, got %d", reopened.RecordCount())
	}
	got, err := reopened.ReadAt(29)
	if err != nil || len(got) != 3 || got[0] != 29 {
		t.Fatalf("rec 29 mismatch: %v %v", got, err)
	}
}

func TestRealHeaderAuxInspection(t *testing.T) {
	path := `C:\dogedata\mainnet\headers_aux.bin`
	st, err := os.Stat(path)
	if err != nil {
		t.Skip("real headers_aux.bin not found")
	}
	t.Logf("headers_aux.bin size: %d bytes (%.2f MiB)", st.Size(), float64(st.Size())/(1024*1024))
	idxPath := path + ".idx"
	idxSt, idxErr := os.Stat(idxPath)
	if idxErr != nil {
		t.Logf("headers_aux.bin.idx stat: %v", idxErr)
	} else {
		t.Logf("headers_aux.bin.idx size: %d bytes (%.2f MiB)", idxSt.Size(), float64(idxSt.Size())/(1024*1024))
		data, rerr := os.ReadFile(idxPath)
		if rerr == nil && len(data) >= 24 {
			magic := string(data[0:4])
			ver := binary.LittleEndian.Uint32(data[4:8])
			indexedSize := int64(binary.LittleEndian.Uint64(data[8:16]))
			count := binary.LittleEndian.Uint64(data[16:24])
			t.Logf("idx header: magic=%q, ver=%d, indexedSize=%d, count=%d (matches aux size: %v)",
				magic, ver, indexedSize, count, indexedSize == st.Size())
		}
	}
	t0 := time.Now()
	a := &HeaderAuxJournal{path: path}
	ok := a.tryLoadOffsetIndex(st.Size())
	elapsed := time.Since(t0)
	t.Logf("tryLoadOffsetIndex: ok=%v, records=%d, took=%v", ok, len(a.offsets), elapsed)
}


