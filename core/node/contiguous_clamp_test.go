// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"sync/atomic"
	"testing"
)

func TestClampContiguousToHeight(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(100)
	bs.ClampContiguousToHeight(50)
	if got := bs.ContiguousRawHeight(); got != 50 {
		t.Fatalf("clamp down got %d want 50", got)
	}
	bs.ClampContiguousToHeight(80)
	if got := bs.ContiguousRawHeight(); got != 50 {
		t.Fatalf("clamp must not raise coverage, got %d", got)
	}
}

func TestBlockStoreProgressHeightIgnoresTipOrphans(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(3_574_073)
	if !blockStoreProgressHeight(bs, 3_574_074) {
		t.Fatal("the download hole must count as progress")
	}
	if blockStoreProgressHeight(bs, 6_395_444) {
		t.Fatal("a body stored at the header tip must not move the sync headline")
	}
}

func TestClampContiguousNotifiesOnRewind(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(6_260_964)
	var got int64
	bs.SetOnContiguousAdvance(func(cont int64) { got = cont })
	bs.ClampContiguousToHeight(3_574_073)
	if got != 3_574_073 {
		t.Fatalf("rewind notify=%d want 3574073", got)
	}
	if bs.ContiguousRawHeight() != 3_574_073 {
		t.Fatalf("contiguous=%d", bs.ContiguousRawHeight())
	}
}

func TestArmHeaderCatchUpIfJournalBehindClampsBodies(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(200)
	var pending atomic.Bool
	// No journal: must not panic.
	if ArmHeaderCatchUpIfJournalBehind(nil, bs, &pending) {
		t.Fatal("nil journal must not arm")
	}
	if pending.Load() {
		t.Fatal("nil journal must not set pending")
	}
}
