// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestShouldSeekThroughputBoostWhenAheadPipelineLarge(t *testing.T) {
	raw := &progressiveRawState{
		inFlight: make(map[int64][32]byte),
		contigRateSamples: []ibdRateSample{
			{at: time.Now().Add(-5 * time.Minute), cum: 1000},
			{at: time.Now(), cum: 1000},
		},
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, g80[:], 534_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(5000)
	frontier := int64(5001)
	raw.inFlight[frontier] = [32]byte{}
	raw.stallingSince = time.Now().Add(-15 * time.Second)
	for h := frontier + 1; h <= frontier+400; h++ {
		raw.inFlight[h] = [32]byte{}
	}

	raw.mu.Lock()
	got := raw.shouldSeekThroughputBoostLocked(bs)
	raw.mu.Unlock()
	if !got {
		t.Fatal("expected boost when ahead pipeline is large and hole is blocked")
	}
}

func TestMaxFrontierClaimPeersDuringBoost(t *testing.T) {
	raw := &progressiveRawState{
		throughputBoostUntil: time.Now().Add(time.Minute),
	}
	raw.mu.Lock()
	got := raw.maxFrontierClaimPeersLocked(nil)
	raw.mu.Unlock()
	if got != ibdBoostMaxFrontierClaimPeers {
		t.Fatalf("boost max peers=%d want %d", got, ibdBoostMaxFrontierClaimPeers)
	}
}

func TestPeerBudgetKeepsDeepFloorDuringThroughputBoost(t *testing.T) {
	raw := &progressiveRawState{
		syncWorkers: 2,
		laneBudgetApplied: map[int]int{
			0: 128,
		},
		laneDelivery: map[int][]laneDeliverySample{
			0: {{at: time.Now(), n: 1}},
		},
		throughputBoostUntil: time.Now().Add(time.Minute),
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, g80[:], 534_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(500_000)
	raw.mu.Lock()
	got := raw.peerInFlightBudgetLocked(bs, 0)
	raw.mu.Unlock()
	// Boost must not clamp lanes: deep body IBD keeps the flat per-peer max.
	if got != ibdPeerInFlightMax {
		t.Fatalf("budget=%d want flat deep-IBD max %d during boost", got, ibdPeerInFlightMax)
	}
}

func TestThroughputTargetScalesWithHeight(t *testing.T) {
	if ibdThroughputTargetBPMForHeight(50_000) < 5000 {
		t.Fatal("early IBD target too low")
	}
	if ibdThroughputTargetBPMForHeight(2_700_000) < 5000 {
		t.Fatal("mid IBD target must stay ambitious (>=5k) so boost races tip+1")
	}
	if ibdThroughputTargetBPMForHeight(4_000_000) < 3500 {
		t.Fatal("late IBD target too low")
	}
	if ibdThroughputTargetBPMForHeight(50_000) < ibdThroughputTargetBPMForHeight(4_000_000) {
		t.Fatal("early target should be at least as high as late")
	}
}

func TestThroughputBoostActiveRequiresFiniteWindow(t *testing.T) {
	raw := &progressiveRawState{
		contigRateSamples: []ibdRateSample{
			{at: time.Now().Add(-2 * time.Minute), cum: 0},
			{at: time.Now(), cum: 50}, // well below mid-chain target
		},
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, g80[:], 534_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(500_000)
	raw.mu.Lock()
	seek := raw.shouldSeekThroughputBoostLocked(bs)
	active := raw.throughputBoostActiveLocked(bs)
	raw.mu.Unlock()
	if !seek {
		t.Fatal("expected seek when short rate is low")
	}
	if active {
		t.Fatal("seeking below target must not keep boost levers permanently armed")
	}
	raw.mu.Lock()
	raw.throughputBoostUntil = time.Now().Add(time.Minute)
	active = raw.throughputBoostActiveLocked(bs)
	raw.mu.Unlock()
	if !active {
		t.Fatal("finite boost window should arm levers")
	}
}

func TestTrimLaneAheadOfFrontier(t *testing.T) {
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{100: {}, 150: {}, 200: {}, 250: {}},
		inFlightLane: map[int64]int{100: 0, 150: 0, 200: 0, 250: 0},
	}
	raw.mu.Lock()
	freed := raw.trimLaneAheadOfFrontierLocked(0, 100, 32)
	raw.mu.Unlock()
	if freed != 3 {
		t.Fatalf("freed=%d want 3 (heights above frontier+32 trimmed)", freed)
	}
	if _, ok := raw.inFlight[150]; ok {
		t.Fatal("expected far-ahead height 150 trimmed")
	}
}

func TestRecentShortContiguousBlocksPerMinuteFrozenReturnsZero(t *testing.T) {
	now := time.Now()
	raw := &progressiveRawState{
		contigRateSamples: []ibdRateSample{
			{at: now.Add(-10 * time.Minute), cum: 1000},
			{at: now.Add(-5 * time.Minute), cum: 2500}, // last advance 5m ago - outside 90s window
		},
	}
	raw.mu.Lock()
	got := raw.recentShortContiguousBlocksPerMinuteLocked()
	raw.mu.Unlock()
	if got != 0 {
		t.Fatalf("frozen tip shortBPM=%v want 0 (must not report pre-stall average)", got)
	}
}

func TestRecentShortContiguousBlocksPerMinute(t *testing.T) {
	now := time.Now()
	raw := &progressiveRawState{
		contigRateSamples: []ibdRateSample{
			{at: now.Add(-60 * time.Second), cum: 0},
			{at: now.Add(-30 * time.Second), cum: 1500},
			{at: now, cum: 3000},
		},
	}
	raw.mu.Lock()
	got := raw.recentShortContiguousBlocksPerMinuteLocked()
	raw.mu.Unlock()
	if got <= 0 {
		t.Fatalf("short rate=%v want >0", got)
	}
}

func TestShouldArmBoostWhenContiguousFrozen(t *testing.T) {
	raw := &progressiveRawState{
		contigRateSamples: []ibdRateSample{
			{at: time.Now().Add(-2 * time.Minute), cum: 500_000},
		},
		inFlight: map[int64][32]byte{500_001: {}, 500_100: {}},
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, g80[:], 534_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(500_000)
	raw.mu.Lock()
	arm := raw.shouldArmThroughputBoostLeversLocked(bs)
	raw.mu.Unlock()
	if !arm {
		t.Fatal("frozen contiguous tip must arm hole-race boost")
	}
}
