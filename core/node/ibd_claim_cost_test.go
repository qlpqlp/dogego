// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

// Test-only fixtures: synthetic in-flight bookkeeping to measure claim-planning cost.
// These never touch chain data; they only exercise the scheduler's map traffic.

func benchInFlightState(n int, lanes int) *progressiveRawState {
	s := &progressiveRawState{
		inFlight:     make(map[int64][32]byte, n),
		inFlightLane: make(map[int64]int, n),
		inFlightAt:   make(map[int64]time.Time, n),
		syncWorkers:  lanes,
	}
	now := time.Now()
	for i := 0; i < n; i++ {
		h := int64(3_266_606 + i)
		s.inFlight[h] = [32]byte{byte(i), byte(i >> 8)}
		s.inFlightLane[h] = i % lanes
		s.inFlightAt[h] = now
	}
	return s
}

// BenchmarkClaimSnapshotCopy measures one inFlight snapshot copy (claimBatch does 2-3 per call).
func BenchmarkClaimSnapshotCopy(b *testing.B) {
	s := benchInFlightState(4096, 25)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := make(map[int64][32]byte, len(s.inFlight))
		for h, hash := range s.inFlight {
			snap[h] = hash
		}
		_ = snap
	}
}

// BenchmarkClaimInFlightAtSnapshot measures the inFlightAt copy planClaimRange does per claim.
func BenchmarkClaimInFlightAtSnapshot(b *testing.B) {
	s := benchInFlightState(4096, 25)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := make(map[int64]time.Time, len(s.inFlightAt))
		for h, at := range s.inFlightAt {
			snap[h] = at
		}
		_ = snap
	}
}

// BenchmarkClaimLaneCount measures inFlightCountForLaneLocked (claimBatch did 2+ per call).
func BenchmarkClaimLaneCount(b *testing.B) {
	s := benchInFlightState(4096, 25)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = s.inFlightCountForLaneLocked(i % 25)
	}
}

// BenchmarkClaimExpireSweep measures expireStaleInFlightLocked (was run per claim, under s.mu).
func BenchmarkClaimExpireSweep(b *testing.B) {
	s := benchInFlightState(4096, 25)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.expireStaleInFlightLocked(3_266_605)
	}
}

// BenchmarkClaimInFlightWindow measures the replacement: one pass that answers busy/when/
// how-many for the whole claim range, including the per-lane count.
func BenchmarkClaimInFlightWindow(b *testing.B) {
	s := benchInFlightState(4096, 25)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.mu.Lock()
		w, _ := s.snapshotInFlightWindowLocked(3_266_607, 3_266_607+4095, i%25)
		s.mu.Unlock()
		_ = w.laneCount()
	}
}

// TestInFlightWindowMatchesMaps guards the flat window against the maps it replaced.
func TestInFlightWindowMatchesMaps(t *testing.T) {
	s := benchInFlightState(64, 4)
	// One claim with no recorded time must stay eligible for a racing lane.
	noTime := int64(3_266_606 + 70)
	s.inFlight[noTime] = [32]byte{9}
	s.inFlightLane[noTime] = 1
	s.mu.Lock()
	w, hi := s.snapshotInFlightWindowLocked(3_266_606, 3_266_606+99, 1)
	s.mu.Unlock()
	if hi != 3_266_606+99 {
		t.Fatalf("hi clamped to %d", hi)
	}
	if got, want := w.count(), len(s.inFlight); got != want {
		t.Fatalf("count %d want %d", got, want)
	}
	wantLane := 0
	for _, l := range s.inFlightLane {
		if l == 1 {
			wantLane++
		}
	}
	if got := w.laneCount(); got != wantLane {
		t.Fatalf("lane count %d want %d", got, wantLane)
	}
	for h := int64(3_266_606); h <= 3_266_606+99; h++ {
		_, wantBusy := s.inFlight[h]
		if got := w.busy(h); got != wantBusy {
			t.Fatalf("height %d busy=%v want %v", h, got, wantBusy)
		}
		if h == noTime {
			continue
		}
		at, okAt := w.claimedAt(h)
		mapAt, okMap := s.inFlightAt[h]
		if okAt != okMap {
			t.Fatalf("height %d claimedAt ok=%v want %v", h, okAt, okMap)
		}
		if okAt && !at.Equal(mapAt) {
			t.Fatalf("height %d claimedAt %v want %v", h, at, mapAt)
		}
	}
	if w.busy(noTime) != true {
		t.Fatal("claim without a recorded time must still read as busy")
	}
	// The lease backdates an unstamped claim by the ahead timeout, so it is
	// already expired and a racing lane may take it.
	if at, ok := w.claimedAt(noTime); ok && time.Since(at) < aheadInFlightTimeout-time.Second {
		t.Fatalf("claim without a recorded time must stay eligible for a racing lane (age %v)", time.Since(at))
	}
	if w.busy(3_266_606 - 1) || w.busy(3_266_606+100) {
		t.Fatal("heights outside the window must not read as busy")
	}
}

// TestInFlightSweepThrottles covers the per-claim sweep throttles.
func TestInFlightSweepThrottles(t *testing.T) {
	s := benchInFlightState(8, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maybeExpireStaleInFlightLocked(0) != 0 {
		t.Fatal("fresh claims must not expire")
	}
	old := time.Now().Add(-time.Hour)
	for h := range s.inFlightAt {
		s.inFlightAt[h] = old
		if lease := s.bodyLeases[h]; lease != nil {
			lease.claimedAt = old
		}
	}
	if s.maybeExpireStaleInFlightLocked(0) != 0 {
		t.Fatal("second sweep within the interval must be skipped")
	}
	s.lastInFlightSweepAt = time.Now().Add(-inFlightSweepInterval - time.Millisecond)
	if s.maybeExpireStaleInFlightLocked(0) != 8 {
		t.Fatal("sweep after the interval must expire stale claims")
	}

	s2 := benchInFlightState(8, 1)
	if got := s2.maybeReleaseStaleInFlightBelowContiguousLocked(3_266_610); got != 5 {
		t.Fatalf("first sweep freed %d want 5 at or below contiguous", got)
	}
	if got := s2.maybeReleaseStaleInFlightBelowContiguousLocked(3_266_610); got != 0 {
		t.Fatalf("unchanged contiguous must not re-sweep, freed %d", got)
	}
	if got := s2.maybeReleaseStaleInFlightBelowContiguousLocked(3_266_612); got != 2 {
		t.Fatalf("advanced contiguous freed %d want 2", got)
	}
}
