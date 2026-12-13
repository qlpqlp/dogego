// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"testing"

	"dogego/chain"
	"dogego/pow"
)

// benchHeaderChain builds a test-only header journal: valid 80-byte header linkage,
// no chain data claims beyond parent/child wiring needed to exercise segment reads.
func benchHeaderChain(tb testing.TB, n int) *HeaderJournal {
	tb.Helper()
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		tb.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		tb.Fatal(err)
	}
	dir := tb.TempDir()
	j, err := OpenHeaderChain(dir, g80[:])
	if err != nil {
		tb.Fatal(err)
	}
	prev := pow.BlockHashLE(g80[:])
	batch := make([][]byte, 0, 2000)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := j.AppendHeaders(batch); err != nil {
			tb.Fatal(err)
		}
		batch = batch[:0]
	}
	for i := 1; i <= n; i++ {
		h := make([]byte, 80)
		copy(h[4:36], prev[:])
		binary.LittleEndian.PutUint32(h[68:72], uint32(i))
		prev = pow.BlockHashLE(h)
		batch = append(batch, h)
		if len(batch) == 2000 {
			flush()
		}
	}
	flush()
	return j
}

// BenchmarkHeaderReadSequential is the best case: every read hits the cached segment.
func BenchmarkHeaderReadSequential(b *testing.B) {
	j := benchHeaderChain(b, 40_000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h80, err := j.ReadHeaderAt(int64(i % 2000))
		if err != nil {
			b.Fatal(err)
		}
		_ = pow.BlockHashLE(h80)
	}
}

// BenchmarkHeaderReadSegmentThrash is the live IBD case: lanes claim at heights spread
// across the 4096-wide download window, so the single segment cache slot misses.
func BenchmarkHeaderReadSegmentThrash(b *testing.B) {
	j := benchHeaderChain(b, 40_000)
	// Alternate between segments the way separate sync lanes do.
	heights := []int64{1_000, 3_500, 6_200, 9_100, 12_400, 15_800, 18_300, 21_900}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h80, err := j.ReadHeaderAt(heights[i%len(heights)])
		if err != nil {
			b.Fatal(err)
		}
		_ = pow.BlockHashLE(h80)
	}
}

// BenchmarkHeaderReadClaimWalk4096 is one claim scan across the download window.
func BenchmarkHeaderReadClaimWalk4096(b *testing.B) {
	j := benchHeaderChain(b, 40_000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		base := int64((i % 4) * 4096)
		for probe := base; probe < base+4096; probe++ {
			h80, err := j.ReadHeaderAt(probe)
			if err != nil {
				b.Fatal(err)
			}
			_ = pow.BlockHashLE(h80)
		}
	}
}

// BenchmarkHashAtClaimWalk4096 is the same claim scan through the cached block ids.
func BenchmarkHashAtClaimWalk4096(b *testing.B) {
	j := benchHeaderChain(b, 40_000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		base := int64((i % 4) * 4096)
		for probe := base; probe < base+4096; probe++ {
			if _, err := j.HashAt(probe); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// TestHashAtMatchesReadHeaderAt guards the cache against returning a stale or wrong id.
func TestHashAtMatchesReadHeaderAt(t *testing.T) {
	j := benchHeaderChain(t, 6_000)
	for _, h := range []int64{0, 1, 1999, 2000, 2001, 4001, 5999} {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			t.Fatalf("read %d: %v", h, err)
		}
		got, err := j.HashAt(h)
		if err != nil {
			t.Fatalf("hash %d: %v", h, err)
		}
		if got != pow.BlockHashLE(h80) {
			t.Fatalf("height %d: cached id != header id", h)
		}
	}
	if _, err := j.HashAt(6_001); err == nil {
		t.Fatal("above tip must error")
	}
}

// TestHashAtSeesAppendedTipSegment covers a partially filled segment growing by append.
func TestHashAtSeesAppendedTipSegment(t *testing.T) {
	j := benchHeaderChain(t, 2_500)
	if _, err := j.HashAt(2_500); err != nil {
		t.Fatalf("tip: %v", err)
	}
	if _, err := j.HashAt(2_501); err == nil {
		t.Fatal("above tip must error")
	}
	tip80, err := j.ReadHeaderAt(2_500)
	if err != nil {
		t.Fatal(err)
	}
	prev := pow.BlockHashLE(tip80)
	next := make([]byte, 80)
	copy(next[4:36], prev[:])
	binary.LittleEndian.PutUint32(next[68:72], 2_501)
	if err := j.AppendHeaders([][]byte{next}); err != nil {
		t.Fatal(err)
	}
	got, err := j.HashAt(2_501)
	if err != nil {
		t.Fatalf("appended height: %v", err)
	}
	if got != pow.BlockHashLE(next) {
		t.Fatal("appended height returned a stale id")
	}
}

// TestHashAtInvalidatedByTruncate covers reorg: the same height must resolve to the new id.
func TestHashAtInvalidatedByTruncate(t *testing.T) {
	j := benchHeaderChain(t, 3_000)
	before, err := j.HashAt(2_500)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.TruncateToHeight(2_499); err != nil {
		t.Fatal(err)
	}
	tip80, err := j.ReadHeaderAt(2_499)
	if err != nil {
		t.Fatal(err)
	}
	prev := pow.BlockHashLE(tip80)
	replacement := make([]byte, 80)
	copy(replacement[4:36], prev[:])
	binary.LittleEndian.PutUint32(replacement[68:72], 0xDEAD)
	if err := j.AppendHeaders([][]byte{replacement}); err != nil {
		t.Fatal(err)
	}
	after, err := j.HashAt(2_500)
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatal("hash cache served a pre-reorg id at height 2500")
	}
	if after != pow.BlockHashLE(replacement) {
		t.Fatal("height 2500 did not resolve to the replacement header")
	}
}
