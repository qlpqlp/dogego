// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import "testing"

// Test-only fixture: synthetic 80-byte headers (distinct nonces) exercise the
// segment manifest bookkeeping only; no chain data is implied.
func TestTipSnapshotNoWaitTracksInMemoryTip(t *testing.T) {
	gen := make([]byte, 80)
	dir := t.TempDir()
	j, err := OpenHeaderChain(dir, gen)
	if err != nil {
		t.Fatal(err)
	}
	batch := make([]byte, 80*5)
	for i := 0; i < 5; i++ {
		h := batch[i*80 : (i+1)*80]
		copy(h, gen)
		h[76] = byte(i + 1) // nonce: keep every header distinct
	}
	if err := j.AppendWireHeaderBatch(batch); err != nil {
		t.Fatal(err)
	}
	want, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	tip, hash, ok := j.TipSnapshotNoWait()
	if !ok || tip != want {
		t.Fatalf("TipSnapshotNoWait tip=%d ok=%v want %d/true", tip, ok, want)
	}
	best, err := j.BestBlockHashHex()
	if err != nil {
		t.Fatal(err)
	}
	if hash != best {
		t.Fatalf("snapshot hash %q != BestBlockHashHex %q", hash, best)
	}

	// Busy write lock: must not block, reports !ok so callers use their disk view.
	j.seg.mu.Lock()
	_, _, ok = j.TipSnapshotNoWait()
	j.seg.mu.Unlock()
	if ok {
		t.Fatal("TipSnapshotNoWait must report !ok while the segment lock is held")
	}

	var nilJ *HeaderJournal
	if _, _, ok := nilJ.TipSnapshotNoWait(); ok {
		t.Fatal("nil journal must report !ok")
	}
}
