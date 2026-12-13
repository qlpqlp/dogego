// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/binary"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dogego/pow"
	"dogego/rpc"
	"dogego/store"
)

// chainWorkFixtureHeader is a test-only fixture: an 80-byte header with chosen
// nBits. The journal stores it without linkage checks. salt yields a different
// branch at the same heights.
func chainWorkFixtureHeader(i, salt int) []byte {
	h := make([]byte, 80)
	binary.LittleEndian.PutUint32(h[72:76], 0x1e0ffff0-uint32((i+salt)%97)*0x100)
	binary.LittleEndian.PutUint32(h[76:80], uint32(i))
	binary.LittleEndian.PutUint32(h[0:4], uint32(salt))
	return h
}

func chainWorkFixtureJournal(t *testing.T, dir string, n int) *store.HeaderJournal {
	t.Helper()
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), chainWorkFixtureHeader(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	appendChainWorkFixture(t, j, 1, n, 0)
	return j
}

func appendChainWorkFixture(t *testing.T, j *store.HeaderJournal, from, to, salt int) {
	t.Helper()
	batch := make([][]byte, 0, to-from)
	for i := from; i < to; i++ {
		batch = append(batch, chainWorkFixtureHeader(i, salt))
	}
	if err := j.AppendHeaders(batch); err != nil {
		t.Fatal(err)
	}
}

func waitChainWorkReady(t *testing.T, c *ChainWorkCache) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !c.Ready() {
		if time.Now().After(deadline) {
			t.Fatal("warm did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func checkChainWork(t *testing.T, c *ChainWorkCache, j *store.HeaderJournal, heights ...int64) {
	t.Helper()
	for _, h := range heights {
		got, ok := c.LookupThrough(j, h)
		want, err := rpc.CumulativeChainWorkBig(j, h)
		if err != nil || !ok || got.Cmp(want) != 0 {
			t.Fatalf("height %d got=%v ok=%v want=%v err=%v", h, got, ok, want, err)
		}
	}
}

func TestChainWorkCacheMatchesFullScan(t *testing.T) {
	const n = 2*chainWorkMarkSpan + 517
	j := chainWorkFixtureJournal(t, t.TempDir(), n)
	c := NewChainWorkCache()
	c.Warm(j)
	waitChainWorkReady(t, c)
	checkChainWork(t, c, j, 0, 1, chainWorkMarkSpan-2, chainWorkMarkSpan-1, chainWorkMarkSpan, 3001, 2*chainWorkMarkSpan-1, n-2, n-1)

	// Headers synced after warm: marks extend on demand, no Invalidate needed.
	appendChainWorkFixture(t, j, n, n+2*chainWorkMarkSpan, 0)
	checkChainWork(t, c, j, n+2*chainWorkMarkSpan-10, n+2*chainWorkMarkSpan-1)
}

func TestChainWorkCacheLookupMisses(t *testing.T) {
	c := NewChainWorkCache()
	if _, ok := c.LookupThrough(nil, 534_000); ok {
		t.Fatal("nil journal must miss")
	}
	j := chainWorkFixtureJournal(t, t.TempDir(), 10)
	if _, ok := c.LookupThrough(j, 10); ok {
		t.Fatal("height above the header tip must miss, not invent work")
	}
	// Not warmed yet: a real height is still answered exactly.
	checkChainWork(t, c, j, 9)
}

func TestChainWorkCachePersistsMarks(t *testing.T) {
	dir := t.TempDir()
	const n = 3*chainWorkMarkSpan + 5
	j := chainWorkFixtureJournal(t, dir, n)
	c := NewChainWorkCache()
	c.Warm(j)
	waitChainWorkReady(t, c)
	if _, err := os.Stat(filepath.Join(dir, chainWorkMarksFile)); err != nil {
		t.Fatalf("marks not persisted: %v", err)
	}

	c2 := NewChainWorkCache()
	c2.buildMu.Lock()
	c2.loadLocked(j)
	c2.buildMu.Unlock()
	c2.mu.RLock()
	loaded := len(c2.marks)
	c2.mu.RUnlock()
	if loaded != 3 {
		t.Fatalf("restart loaded %d marks, want 3", loaded)
	}
	checkChainWork(t, c2, j, n-1, 2*chainWorkMarkSpan+7)
}

// TestChainWorkCacheFollowsRewindWithoutInvalidate: a header rewind onto a
// different branch must never serve the old branch's work, even when the
// rewind path forgets to call Invalidate.
func TestChainWorkCacheFollowsRewindWithoutInvalidate(t *testing.T) {
	dir := t.TempDir()
	const n = 4*chainWorkMarkSpan + 33
	j := chainWorkFixtureJournal(t, dir, n)
	c := NewChainWorkCache()
	c.Warm(j)
	waitChainWorkReady(t, c)
	checkChainWork(t, c, j, n-1)

	fork := int64(chainWorkMarkSpan + 10)
	if err := j.TruncateToHeight(fork); err != nil {
		t.Fatal(err)
	}
	appendChainWorkFixture(t, j, int(fork)+1, n+50, 7)
	checkChainWork(t, c, j, fork, fork+1, 2*chainWorkMarkSpan-1, 3*chainWorkMarkSpan, n+49)
	c.mu.RLock()
	marks := append([]chainWorkMark(nil), c.marks...)
	c.mu.RUnlock()
	for i, m := range marks {
		h80, err := j.ReadHeaderAt(int64(i+1)*chainWorkMarkSpan - 1)
		if err != nil || pow.BlockHashLE(h80) != m.hash {
			t.Fatalf("mark %d does not match the journal after rewind (err=%v)", i, err)
		}
	}

	// A restart after the rewind must drop the persisted old-branch marks too.
	c2 := NewChainWorkCache()
	checkChainWork(t, c2, j, 3*chainWorkMarkSpan+1, n+49)
}

func TestChainWorkCacheIgnoresCorruptMarksFile(t *testing.T) {
	dir := t.TempDir()
	const n = 2*chainWorkMarkSpan + 1
	j := chainWorkFixtureJournal(t, dir, n)
	if err := os.WriteFile(filepath.Join(dir, chainWorkMarksFile), []byte("DGCWMRK1 not a marks file at all, checksum fails"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewChainWorkCache()
	checkChainWork(t, c, j, n-1)
}

func TestChainWorkCacheExtend(t *testing.T) {
	c := NewChainWorkCache()
	c.tip = chainWorkMemo{height: 0, work: big.NewInt(100)}
	c.Extend(0, 1, big.NewInt(7))
	if c.tip.height != 1 || c.tip.work.Cmp(big.NewInt(107)) != 0 {
		t.Fatalf("tip=%d work=%v", c.tip.height, c.tip.work)
	}
	c.Extend(5, 6, big.NewInt(1))
	if c.tip.work != nil {
		t.Fatal("non-contiguous Extend must drop the tip memo")
	}
}

func TestHeaderProofInvalidBitsCountsZero(t *testing.T) {
	h := make([]byte, 80)
	binary.LittleEndian.PutUint32(h[72:76], 0x00800000) // negative compact target
	if w := headerProof(h); w.Sign() != 0 {
		t.Fatalf("invalid bits work=%v want 0 (Core GetBlockProof)", w)
	}
}
