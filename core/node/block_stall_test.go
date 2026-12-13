// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

func TestMaybePenalizeStallingPeerReleasesFrontier(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 5
	bs.contiguousMu.Unlock()

	raw := &progressiveRawState{
		inFlight:      map[int64][32]byte{6: {}},
		inFlightLane:  map[int64]int{6: 0},
		laneAddr:      map[int]string{0: "93.184.216.1:22556"},
		stallingSince: time.Now().Add(-3 * time.Second),
	}
	scorer := NewBlockPeerScorer()
	stallPeer, stalled := raw.maybePenalizeStallingPeer(bs, scorer, nil)
	if !stalled || stallPeer == "" {
		t.Fatalf("expected stall penalty, got peer=%q stalled=%v", stallPeer, stalled)
	}
	if len(raw.inFlight) != 0 {
		t.Fatalf("inFlight %v want empty", raw.inFlight)
	}
	stats, ok := scorer.Stats("93.184.216.1:22556")
	if !ok || stats.Failures == 0 {
		t.Fatalf("peer failure not recorded: %+v ok=%v", stats, ok)
	}
}

func TestMaybePenalizeStallingPeerWaitsForTimeout(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 0
	bs.contiguousMu.Unlock()

	raw := &progressiveRawState{
		inFlight:      map[int64][32]byte{1: {}},
		inFlightLane:  map[int64]int{1: 0},
		stallingSince: time.Now().Add(-500 * time.Millisecond),
	}
	if _, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil); stalled {
		t.Fatal("expected no penalty before blockStallingTimeout")
	}
	if len(raw.inFlight) != 1 {
		t.Fatal("claim should remain in flight")
	}
}

func TestBlockStallingTimeoutDefaultIsTwoSeconds(t *testing.T) {
	if got := blockStallingTimeoutFor(nil); got != blockStallingTimeoutDefault {
		t.Fatalf("timeout=%v want %v", got, blockStallingTimeoutDefault)
	}
	bs := &BlockStoreCtx{}
	if got := blockStallingTimeoutFor(bs); got != blockStallingTimeoutDefault {
		t.Fatalf("unset state timeout=%v want %v", got, blockStallingTimeoutDefault)
	}
	raw := &progressiveRawState{}
	if got := raw.blockStallingTimeoutFor(bs); got != blockStallingTimeoutDefault {
		t.Fatalf("adaptive default=%v want %v", got, blockStallingTimeoutDefault)
	}
}

func TestAdaptiveBlockStallingTimeoutDoublesAndHalves(t *testing.T) {
	raw := &progressiveRawState{}
	raw.mu.Lock()
	raw.noteBlockStallingDisconnectLocked()
	if raw.blockStallingTimeoutCur != 4*time.Second {
		t.Fatalf("after disconnect got %v want 4s", raw.blockStallingTimeoutCur)
	}
	raw.noteBlockStallingDisconnectLocked()
	if raw.blockStallingTimeoutCur != 8*time.Second {
		t.Fatalf("after 2nd disconnect got %v want 8s", raw.blockStallingTimeoutCur)
	}
	for i := 0; i < 10; i++ {
		raw.noteBlockStallingDisconnectLocked()
	}
	if raw.blockStallingTimeoutCur != blockStallingTimeoutBodyIBDCap {
		t.Fatalf("cap got %v want %v", raw.blockStallingTimeoutCur, blockStallingTimeoutBodyIBDCap)
	}
	raw.noteContiguousProgressStallTimeoutLocked()
	if raw.blockStallingTimeoutCur != blockStallingTimeoutBodyIBDCap/2 {
		t.Fatalf("after tip advance got %v want %v", raw.blockStallingTimeoutCur, blockStallingTimeoutBodyIBDCap/2)
	}
	raw.mu.Unlock()
}

func TestDeepBodyIBDStallTimeoutFloor(t *testing.T) {
	raw := &progressiveRawState{
		lastTip:               6_000_000,
		contiguousCheckpoint:  3_000_000,
		blockStallingTimeoutCur: 0,
	}
	raw.mu.Lock()
	if got := raw.currentBlockStallingTimeoutLocked(); got != blockStallingTimeoutBodyIBDFloor {
		t.Fatalf("deep IBD floor=%v want %v", got, blockStallingTimeoutBodyIBDFloor)
	}
	raw.noteBlockStallingDisconnectLocked()
	wantAfter := blockStallingTimeoutBodyIBDFloor * 2
	if wantAfter > blockStallingTimeoutBodyIBDCap {
		wantAfter = blockStallingTimeoutBodyIBDCap
	}
	if raw.blockStallingTimeoutCur != wantAfter {
		t.Fatalf("after disconnect got %v want %v", raw.blockStallingTimeoutCur, wantAfter)
	}
	raw.noteContiguousProgressStallTimeoutLocked()
	if raw.blockStallingTimeoutCur != blockStallingTimeoutBodyIBDFloor {
		t.Fatalf("halve must stop at floor %v got %v", blockStallingTimeoutBodyIBDFloor, raw.blockStallingTimeoutCur)
	}
	// Explicit sub-floor value must still read as floor.
	raw.blockStallingTimeoutCur = 2 * time.Second
	if got := raw.currentBlockStallingTimeoutLocked(); got != blockStallingTimeoutBodyIBDFloor {
		t.Fatalf("clamped floor=%v want %v", got, blockStallingTimeoutBodyIBDFloor)
	}
	raw.mu.Unlock()

	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 3_000_000
	bs.contiguousMu.Unlock()
	raw2 := &progressiveRawState{
		lastTip:               6_000_000,
		contiguousCheckpoint:  3_000_000,
		inFlight:              map[int64][32]byte{3_000_001: {}},
		inFlightLane:          map[int64]int{3_000_001: 0},
		laneAddr:              map[int]string{0: "1.2.3.4:22556"},
		stallingSince:         time.Now().Add(-3 * time.Second),
	}
	if peer, stalled := raw2.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil); stalled || peer != "" {
		t.Fatalf("must not disconnect at 3s during deep IBD (%s floor), peer=%q stalled=%v", blockStallingTimeoutBodyIBDFloor, peer, stalled)
	}
	raw2.stallingSince = time.Now().Add(-9 * time.Second)
	if peer, stalled := raw2.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil); stalled || peer != "" {
		t.Fatalf("must not disconnect at 9s during deep IBD (%s floor), peer=%q stalled=%v", blockStallingTimeoutBodyIBDFloor, peer, stalled)
	}
	raw2.stallingSince = time.Now().Add(-blockStallingTimeoutBodyIBDFloor - time.Second)
	peer, stalled := raw2.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if !stalled || peer != "1.2.3.4:22556" {
		t.Fatalf("expected disconnect after %s floor (no journal → not BodiesBehindHeaders), peer=%q stalled=%v", blockStallingTimeoutBodyIBDFloor, peer, stalled)
	}
	if raw2.blockStallingTimeoutCur != wantAfter {
		t.Fatalf("after deep-IBD stall got %v want %v", raw2.blockStallingTimeoutCur, wantAfter)
	}
}

func TestMaybePenalizeStallingPeerCancelsActiveGetdata(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 5
	bs.contiguousMu.Unlock()

	canceled := false
	raw := &progressiveRawState{
		inFlight:      map[int64][32]byte{6: {}, 7: {}},
		inFlightLane:  map[int64]int{6: 0, 7: 0},
		laneAddr:      map[int]string{0: "93.184.216.1:22556"},
		stallingSince: time.Now().Add(-3 * time.Second),
		activeBatch:   map[int]*batchSlot{0: {cancel: func() { canceled = true }}},
	}
	peer, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if !stalled || peer != "93.184.216.1:22556" {
		t.Fatalf("expected stall disconnect, peer=%q stalled=%v", peer, stalled)
	}
	if !canceled {
		t.Fatal("stalled getdata context must be canceled so another peer can fetch the hole")
	}
	if len(raw.inFlight) != 0 {
		t.Fatalf("inFlight %v want empty after stall", raw.inFlight)
	}
	if raw.blockStallingTimeoutCur != 4*time.Second {
		t.Fatalf("adaptive timeout after stall=%v want 4s", raw.blockStallingTimeoutCur)
	}
}

func TestMaybePenalizeStallingPeerOnlyTipPlusOne(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 5
	bs.contiguousMu.Unlock()

	// Ahead heights only: window cannot move because of tip+1, but tip+1 is not in-flight.
	// Without headers ahead of contiguous, orphan-hole reclaim must not fire either.
	raw := &progressiveRawState{
		inFlight:      map[int64][32]byte{8: {}, 9: {}},
		inFlightLane:  map[int64]int{8: 1, 9: 1},
		laneAddr:      map[int]string{1: "1.2.3.4:22556"},
		stallingSince: time.Now().Add(-time.Minute),
		lastTip:       5, // headers not ahead of contiguous
	}
	if peer, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil); stalled || peer != "" {
		t.Fatalf("must not stall non-frontier peer, peer=%q stalled=%v", peer, stalled)
	}
	if len(raw.inFlight) != 2 {
		t.Fatal("ahead claims must remain when frontier is free and headers are not ahead")
	}
}

func TestOrphanHoleStallRebalancesAhead(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 50
	bs.contiguousMu.Unlock()

	raw := &progressiveRawState{
		inFlight:          map[int64][32]byte{60: {}, 61: {}, 62: {}, 400: {}, 401: {}},
		inFlightLane:      map[int64]int{60: 1, 61: 1, 62: 2, 400: 1, 401: 2},
		laneAddr:          map[int]string{1: "1.1.1.1:22556", 2: "2.2.2.2:22556"},
		syncWorkers:       4,
		lastTip:           5000, // bodies lag headers
		orphanHoleSince:   time.Now().Add(-blockStallingTimeoutBodyIBDFloor - time.Second),
		softStallFrontier: -1,
	}
	ch := raw.HoleReclaimWaitCh()
	peer, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if stalled || peer != "" {
		t.Fatalf("orphan hole reclaim must not hard-stall a peer, peer=%q stalled=%v", peer, stalled)
	}
	// Dual-queue: keep a Core-sized ahead window (256-1024). Five ahead heights stay;
	// reclaim wakes pumps + may cancel one ahead-only batch instead of wiping the stripe.
	if _, ok := raw.inFlight[60]; !ok {
		t.Fatal("near ahead height 60 must remain after orphan-hole reclaim")
	}
	if _, ok := raw.inFlight[400]; !ok {
		t.Fatal("far ahead height 400 must remain while under the dual-queue ahead keep count")
	}
	if !raw.orphanHoleSince.IsZero() {
		t.Fatal("orphanHoleSince must reset after fire")
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("orphan-hole reclaim must signal HoleReclaimWaitCh")
	}
}

func TestOrphanHoleReclaimClearsPeerMissAndSoftStall(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 50
	bs.contiguousMu.Unlock()

	raw := &progressiveRawState{
		inFlight:          map[int64][32]byte{60: {}, 61: {}},
		inFlightLane:      map[int64]int{60: 1, 61: 2},
		laneAddr:          map[int]string{1: "1.1.1.1:22556", 2: "2.2.2.2:22556"},
		syncWorkers:       4,
		lastTip:           5000,
		orphanHoleSince:   time.Now().Add(-blockStallingTimeoutBodyIBDFloor - time.Second),
		softStallPeer:     "1.1.1.1:22556",
		softStallAt:       time.Now().Add(-time.Minute),
		softStallFrontier: -1,
		heightPeerMiss: map[int64]map[string]time.Time{
			51: {
				"1.1.1.1:22556": time.Now().Add(time.Minute),
				"2.2.2.2:22556": time.Now().Add(time.Minute),
			},
			60: {"1.1.1.1:22556": time.Now().Add(time.Minute)},
		},
	}
	peer, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if stalled || peer != "" {
		t.Fatalf("orphan hole reclaim must not hard-stall, peer=%q stalled=%v", peer, stalled)
	}
	if _, ok := raw.heightPeerMiss[51]; ok {
		t.Fatalf("heightPeerMiss at frontier 51 must be cleared, got %v", raw.heightPeerMiss[51])
	}
	if _, ok := raw.heightPeerMiss[60]; !ok {
		t.Fatal("heightPeerMiss at non-frontier height must remain")
	}
	if raw.softStallPeer != "" || !raw.softStallAt.IsZero() {
		t.Fatalf("softStallPeer/At must clear, peer=%q at=%v", raw.softStallPeer, raw.softStallAt)
	}
	// Dual-queue: nearby ahead in-flight is retained so parallel stripes keep moving.
	if len(raw.inFlight) == 0 {
		t.Fatal("near ahead in-flight must not be wiped on orphan-hole reclaim")
	}
	if _, ok := raw.inFlight[60]; !ok {
		t.Fatal("near ahead height 60 must remain")
	}
}

func TestOrphanHoleStallStartsTimer(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 10
	bs.contiguousMu.Unlock()

	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{20: {}},
		inFlightLane: map[int64]int{20: 0},
		lastTip:      100,
	}
	if _, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil); stalled {
		t.Fatal("first observation must only start orphanHoleSince")
	}
	if raw.orphanHoleSince.IsZero() {
		t.Fatal("expected orphanHoleSince to start while hole free and bodies lag")
	}
	if len(raw.inFlight) != 1 {
		t.Fatal("must not free ahead before orphan timeout")
	}
}

func TestOrphanHoleReclaimCancelsHungBatchesWhenAheadEmpty(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 50
	bs.contiguousMu.Unlock()

	canceled := 0
	raw := &progressiveRawState{
		inFlight:          map[int64][32]byte{},
		lastTip:           5000,
		orphanHoleSince:   time.Now().Add(-blockStallingTimeoutBodyIBDFloor - time.Second),
		softStallFrontier: -1,
		activeBatch: map[int]*batchSlot{
			0: {cancel: func() { canceled++ }},
			3: {cancel: func() { canceled++ }},
		},
	}
	ch := raw.HoleReclaimWaitCh()
	peer, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if stalled || peer != "" {
		t.Fatalf("ahead=0 orphan reclaim must not hard-stall, peer=%q stalled=%v", peer, stalled)
	}
	if canceled != 2 {
		t.Fatalf("canceled=%d want 2 hung activeBatch slots cleared", canceled)
	}
	if len(raw.activeBatch) != 0 {
		t.Fatalf("activeBatch must be empty after reclaim, got %d", len(raw.activeBatch))
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("ahead=0 orphan reclaim must signal HoleReclaimWaitCh")
	}
}

func TestCancelAllActiveBatchesSignalsHoleReclaim(t *testing.T) {
	raw := &progressiveRawState{
		activeBatch: map[int]*batchSlot{
			0: {cancel: func() {}},
			1: {cancel: func() {}},
		},
		idleFull: true,
	}
	ch := raw.HoleReclaimWaitCh()
	n := raw.cancelAllActiveBatches()
	if n != 2 {
		t.Fatalf("canceled=%d want 2", n)
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("cancelAllActiveBatches must wake HoleReclaimWaitCh for immediate reassign")
	}
	if raw.idleFull {
		t.Fatal("idleFull must clear so claimBatch can run")
	}
}
