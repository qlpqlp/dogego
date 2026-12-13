// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"
)

// Test-only fixture: synthetic aux blobs so the journal has mixed empty/non-empty records.
func newAuxJournalFixture(t *testing.T, blobs [][]byte) *HeaderAuxJournal {
	t.Helper()
	aux, err := OpenHeaderAuxJournal(filepath.Join(t.TempDir(), "headers_aux.bin"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := aux.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	return aux
}

func auxFixtureBlobs(n int) [][]byte {
	out := make([][]byte, n)
	for i := range out {
		if i%3 == 1 {
			continue // empty slot
		}
		out[i] = bytes.Repeat([]byte{byte(i)}, 5+i%7)
	}
	return out
}

func TestSnapshotRangeMatchesReadAt(t *testing.T) {
	blobs := auxFixtureBlobs(40)
	aux := newAuxJournalFixture(t, blobs)
	for _, tc := range [][2]int64{{0, 39}, {10, 20}, {39, 39}, {0, 0}, {35, 100}} {
		snap, err := aux.SnapshotRange(tc[0], tc[1])
		if err != nil {
			t.Fatalf("range %v: %v", tc, err)
		}
		if snap.From != tc[0] {
			t.Fatalf("range %v: from %d", tc, snap.From)
		}
		wantThrough := tc[1]
		if wantThrough > 39 {
			wantThrough = 39
		}
		if snap.Through != wantThrough {
			t.Fatalf("range %v: through %d want %d", tc, snap.Through, wantThrough)
		}
		for h := snap.From; h <= snap.Through; h++ {
			got, err := snap.Blob(h)
			if err != nil {
				t.Fatalf("blob %d: %v", h, err)
			}
			if !bytes.Equal(got, blobs[h]) {
				t.Fatalf("blob %d mismatch", h)
			}
		}
		if _, err := snap.Blob(snap.Through + 1); err == nil {
			t.Fatalf("range %v: blob past Through must fail", tc)
		}
	}
	// Bytes read equal the span, never the whole file.
	snap, err := aux.SnapshotRange(30, 32)
	if err != nil {
		t.Fatal(err)
	}
	wantLen := int(aux.offsets[33] - aux.offsets[30])
	if len(snap.data) != wantLen {
		t.Fatalf("snapshot read %d bytes want %d", len(snap.data), wantLen)
	}
	empty, err := aux.SnapshotRange(50, 60)
	if err != nil || empty.Through >= empty.From {
		t.Fatalf("out-of-range snapshot: through=%d from=%d err=%v", empty.Through, empty.From, err)
	}
}

func TestRewriteRecordsRangeInPlaceKeepsHeadAndTail(t *testing.T) {
	blobs := auxFixtureBlobs(60)
	aux := newAuxJournalFixture(t, blobs)
	replace := map[int64][]byte{
		22: bytes.Repeat([]byte{0xAA}, 300),
		25: bytes.Repeat([]byte{0xBB}, 2),
	}
	aux.mu.Lock()
	handled, err := aux.rewriteTailInPlaceLocked(20, 30, replace)
	aux.mu.Unlock()
	if err != nil || !handled {
		t.Fatalf("in-place rewrite handled=%v err=%v", handled, err)
	}
	for h := int64(0); h < 60; h++ {
		want := blobs[h]
		if r, ok := replace[h]; ok {
			want = r
		}
		got, err := aux.ReadAt(h)
		if err != nil {
			t.Fatalf("read %d: %v", h, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("height %d: got %d bytes want %d", h, len(got), len(want))
		}
	}
	// Offsets must agree with a fresh scan of the file.
	reopened, err := OpenHeaderAuxJournal(aux.path, 60)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(reopened.offsets) != fmt.Sprint(aux.offsets) {
		t.Fatalf("offsets diverge from on-disk layout")
	}
}

func TestRewriteRecordsRangeFromZeroUsesFullPath(t *testing.T) {
	aux := newAuxJournalFixture(t, auxFixtureBlobs(10))
	aux.mu.Lock()
	handled, _ := aux.rewriteTailInPlaceLocked(0, 5, nil)
	aux.mu.Unlock()
	if handled {
		t.Fatal("from=0 must use the full rewrite path")
	}
	if err := aux.rewriteRecordsRange(0, 5, map[int64][]byte{1: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	got, _ := aux.ReadAt(1)
	if string(got) != "x" {
		t.Fatalf("height 1 = %q", got)
	}
}
