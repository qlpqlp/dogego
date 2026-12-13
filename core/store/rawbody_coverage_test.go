// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"path/filepath"
	"testing"

	"dogego/pow"
)

// coverageTestChain builds a linked test-only header chain with valid single-tx bodies.
func coverageTestChain(t *testing.T, n int) (*HeaderJournal, *RawBlockStore, [][]byte) {
	t.Helper()
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	bodies := [][]byte{MakeTestBlockRaw(t, g80[:])}
	j, err := OpenHeaderJournal(filepath.Join(dir, "headers.bin"), bodies[0][:80])
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < n; i++ {
		hdr := append([]byte(nil), bodies[i-1][:80]...)
		prev := pow.BlockHashLE(bodies[i-1][:80])
		copy(hdr[4:36], prev[:])
		hdr[76] = byte(i)
		body := MakeTestBlockRaw(t, hdr)
		if err := j.AppendHeaders([][]byte{body[:80]}); err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, body)
	}
	raw, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return j, raw, bodies
}

func TestContiguousRawBodyHeightResumesAndSeesRemove(t *testing.T) {
	j, raw, bodies := coverageTestChain(t, 5)
	put := func(i int) {
		t.Helper()
		if err := raw.Put(pow.BlockHashLE(bodies[i][:80]), bodies[i]); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		put(i)
	}
	if got, err := ContiguousRawBodyHeight(j, raw); err != nil || got != 2 {
		t.Fatalf("contiguous %d err %v, want 2", got, err)
	}
	if m := raw.contigMemo.Load(); m == nil || m.height != 2 {
		t.Fatalf("memo %+v, want height 2", m)
	}
	put(3)
	if got, _ := ContiguousRawBodyHeight(j, raw); got != 3 {
		t.Fatalf("after put 3: contiguous %d, want 3", got)
	}
	if err := raw.Remove(pow.BlockHashLE(bodies[1][:80])); err != nil {
		t.Fatal(err)
	}
	if got, _ := ContiguousRawBodyHeight(j, raw); got != 0 {
		t.Fatalf("after removing height 1: contiguous %d, want 0", got)
	}
}

func TestFilterRepairResumesAfterCheckedHeights(t *testing.T) {
	j, raw, bodies := coverageTestChain(t, 4)
	for _, b := range bodies {
		if err := raw.Put(pow.BlockHashLE(b[:80]), b); err != nil {
			t.Fatal(err)
		}
	}
	filters, err := OpenBlockFilterIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = filters.Close() })
	calls := 0
	failAt := pow.BlockHashLE(bodies[2][:80])
	fail := true
	index := func(hashLE [32]byte, _ []byte) error {
		calls++
		if fail && hashLE == failAt {
			return errTestIndexFail
		}
		return nil
	}
	if _, err := RepairBlockFiltersFromRaw(j, raw, filters, index); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatalf("first pass indexed %d heights, want 4", calls)
	}
	fail = false
	calls = 0
	if _, err := RepairBlockFiltersFromRaw(j, raw, filters, index); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("second pass indexed %d heights, want 2 (resume at the failed height)", calls)
	}
	calls = 0
	if _, err := RepairBlockFiltersFromRaw(j, raw, filters, index); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("third pass indexed %d heights, want 0", calls)
	}
}

type testIndexErr struct{}

func (testIndexErr) Error() string { return "test-only index failure" }

var errTestIndexFail error = testIndexErr{}
