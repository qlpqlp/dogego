// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

// TestUnstickStaleBelowContiguousClearsDeadlock reproduces the live mainnet failure mode:
// many inFlight heights below contiguous (ahead=0, hole free) with hung activeBatch slots
// that blocked claimBatch forever.
func TestUnstickStaleBelowContiguousClearsDeadlock(t *testing.T) {
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
		activeBatch:  map[int]*batchSlot{},
	}
	cont := int64(3057072)
	// 31 heights entirely below contiguous tip (hole at 3057073 free).
	for i := 0; i < 31; i++ {
		h := cont - int64(i) - 1
		raw.inFlight[h] = [32]byte{byte(i)}
		raw.inFlightLane[h] = i % 8
	}
	canceled := 0
	for lane := 0; lane < 8; lane++ {
		raw.activeBatch[lane] = &batchSlot{
			cancel: func() { canceled++ },
		}
	}
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(cont)

	freed, nCancel := raw.unstickStaleBelowContiguous(bs)
	if freed != 31 {
		t.Fatalf("freed=%d want 31", freed)
	}
	if nCancel != 8 {
		t.Fatalf("canceled slots=%d want 8", nCancel)
	}
	if canceled != 8 {
		t.Fatalf("cancel callbacks=%d want 8", canceled)
	}
	if raw.hasInFlightHeights() {
		t.Fatal("inFlight must be empty after unstick")
	}
	if raw.laneHasActiveBatch(0) {
		t.Fatal("activeBatch must be cleared")
	}
}

// TestUnstickDoesNotCancelFreshNearTipBatch reproduces live cancel thrash:
// hole free, ahead=0, workers calling unstick every pump tick must not abort a
// getdata window younger than the stall floor (was ~9 contig/min).
func TestUnstickDoesNotCancelFreshNearTipBatch(t *testing.T) {
	canceled := 0
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
		activeBatch: map[int]*batchSlot{
			3: {
				started: time.Now(),
				cancel:  func() { canceled++ },
			},
		},
		lastTip: 6_381_885,
	}
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(6_381_494) // ~391 behind → body IBD stall floor

	freed, nCancel := raw.unstickStaleBelowContiguous(bs)
	if freed != 0 {
		t.Fatalf("freed=%d want 0", freed)
	}
	if nCancel != 0 || canceled != 0 {
		t.Fatalf("canceled slots=%d callbacks=%d want 0 (fresh batch)", nCancel, canceled)
	}
	if !raw.laneHasActiveBatch(3) {
		t.Fatal("fresh near-tip activeBatch must survive unstick")
	}
}

// TestUnstickCancelsHungNearTipBatch still reclaims after the stall floor.
func TestUnstickCancelsHungNearTipBatch(t *testing.T) {
	canceled := 0
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
		activeBatch: map[int]*batchSlot{
			3: {
				started: time.Now().Add(-blockStallingTimeoutBodyIBDFloor - time.Second),
				cancel:  func() { canceled++ },
			},
		},
		lastTip: 6_381_885,
	}
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(6_381_494)

	_, nCancel := raw.unstickStaleBelowContiguous(bs)
	if nCancel != 1 || canceled != 1 {
		t.Fatalf("canceled slots=%d callbacks=%d want 1 hung batch", nCancel, canceled)
	}
	if raw.laneHasActiveBatch(3) {
		t.Fatal("hung batch must clear")
	}
}

// TestEmptyActiveBatchNotCanceledMidWave keeps a fresh activeBatch when inFlight is
// briefly empty (pipeline wave / last OnStored before endBatch).
func TestEmptyActiveBatchNotCanceledMidWave(t *testing.T) {
	raw := &progressiveRawState{
		activeBatch: map[int]*batchSlot{
			4: {started: time.Now(), cancel: func() {}},
		},
		lastTip: 1000,
	}
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(900)
	if raw.laneActiveBatchHung(bs, 4) {
		t.Fatal("fresh empty activeBatch must not be treated as hung")
	}
}

// TestGhostFrontierLeaseDoesNotBlockFreeHole reproduces the old live IBD freeze:
// tip+1 free with no primary ownership must discard a stale racing lease.
func TestGhostFrontierLeaseDoesNotBlockFreeHole(t *testing.T) {
	raw := &progressiveRawState{
		inFlight:         map[int64][32]byte{},
		inFlightLane:     map[int64]int{},
		bodyLeases:       map[int64]*bodyLease{},
		heightPeerMiss:   map[int64]map[string]time.Time{},
		activeBatch:      map[int]*batchSlot{},
		emptyClaimStreak: 8,
	}
	hole := int64(3254993)
	raw.bodyLeases[hole] = &bodyLease{ownerLane: 0, raceLanes: map[int]time.Time{
		1: time.Now().Add(time.Minute),
		2: time.Now().Add(time.Minute),
		3: time.Now().Add(time.Minute),
	}}
	raw.heightPeerMiss[hole] = map[string]time.Time{"peer-a:22556": time.Now().Add(time.Minute)}
	bs := &BlockStoreCtx{}
	bs.SeedContiguousTip(hole - 1)

	freed, canceled := raw.unstickStaleBelowContiguous(bs)
	_ = freed
	_ = canceled
	raw.mu.Lock()
	raw.ensureBodyLeasesLocked()
	if _, ok := raw.bodyLeases[hole]; ok {
		t.Fatal("ghost body lease must clear when hole is free")
	}
	if _, ok := raw.heightPeerMiss[hole]; ok {
		t.Fatal("heightPeerMiss at free hole must clear on unstick")
	}
	if raw.laneClaimsFrontierLocked(hole, 0) {
		t.Fatal("lane must not claim free hole via ghost extras")
	}
	if raw.frontierClaimCountLocked(hole) != 0 {
		t.Fatalf("frontierClaimCount=%d want 0", raw.frontierClaimCountLocked(hole))
	}
	raw.mu.Unlock()

	// mayClaim must allow any lane once the hole is free.
	if !raw.mayClaimContiguousHole(bs, 0, 8, hole, false) {
		t.Fatal("mayClaimContiguousHole must allow tip+1 when inflight empty")
	}
}

func TestInFlightMergeIgnoresBelowContiguousFrontier(t *testing.T) {
	inFlight := map[int64][32]byte{
		100: {},
		101: {},
		250: {},
	}
	frontier := int64(201)
	low := int64(-1)
	for h := range inFlight {
		if h < frontier {
			continue
		}
		if low < 0 || h < low {
			low = h
		}
	}
	if low != 250 {
		t.Fatalf("low=%d want 250 (ignore heights below frontier)", low)
	}
}
