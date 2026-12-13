// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

// Test-only state: claims written before a sleep/hibernate jump must all be
// forgotten at once so the first peer that handshakes after wake gets getdata
// for contiguous+1 instead of skipping heights another (dead) lane still owns.
func TestResetBodyDownloadAfterResumeDropsEveryClaim(t *testing.T) {
	canceled := 0
	raw := &progressiveRawState{
		inFlight:          map[int64][32]byte{},
		inFlightLane:      map[int64]int{},
		inFlightAt:        map[int64]time.Time{},
		bodyLeases:        map[int64]*bodyLease{},
		laneDownloadSince: map[int]time.Time{},
		heightPeerMiss:    map[int64]map[string]time.Time{},
		activeBatch: map[int]*batchSlot{
			1: {cancel: func() { canceled++ }},
			2: {cancel: func() { canceled++ }},
		},
		idleFull:      true,
		tipRaceHole:   6404341,
		tipRaceAsked:  map[string]time.Time{"a:22556": time.Now()},
		stallingSince: time.Now().Add(-time.Hour),
	}
	for h := int64(6404341); h < 6404341+48; h++ {
		lane := 1 + int(h%2)
		raw.inFlight[h] = [32]byte{byte(h)}
		raw.inFlightLane[h] = lane
		raw.inFlightAt[h] = time.Now().Add(-11 * time.Hour)
		raw.bodyLeases[h] = &bodyLease{ownerLane: lane}
	}
	raw.laneDownloadSince[1] = time.Now().Add(-11 * time.Hour)
	raw.heightPeerMiss[6404341] = map[string]time.Time{"a:22556": time.Now().Add(time.Minute)}

	if n := raw.resetBodyDownloadAfterResume(); n != 48 {
		t.Fatalf("released %d want 48", n)
	}
	if canceled != 2 {
		t.Fatalf("canceled %d active batch slots want 2", canceled)
	}
	raw.mu.Lock()
	defer raw.mu.Unlock()
	if len(raw.inFlight) != 0 || len(raw.inFlightLane) != 0 || len(raw.inFlightAt) != 0 || len(raw.bodyLeases) != 0 {
		t.Fatalf("claims left: inFlight=%d lane=%d at=%d leases=%d", len(raw.inFlight), len(raw.inFlightLane), len(raw.inFlightAt), len(raw.bodyLeases))
	}
	if len(raw.activeBatch) != 0 {
		t.Fatalf("activeBatch left %d", len(raw.activeBatch))
	}
	if raw.idleFull {
		t.Fatal("idleFull must clear so the body pump runs again")
	}
	if !raw.stallingSince.IsZero() {
		t.Fatal("stallingSince from before the jump must clear")
	}
	if raw.heightPeerMiss != nil {
		t.Fatal("per-peer height misses from before the jump must clear")
	}
	if raw.tipRaceAsked != nil || raw.tipRaceHole != -1 {
		t.Fatal("tip race memory must reset so dead peers are not remembered as asked")
	}
	if raw.heightInFlightNoLock(6404341) {
		t.Fatal("hole must be free after reset")
	}
}

// Nil receiver and an empty state must be safe: the resume path runs on SPV nodes too.
func TestResetBodyDownloadAfterResumeEmpty(t *testing.T) {
	var nilRaw *progressiveRawState
	if n := nilRaw.resetBodyDownloadAfterResume(); n != 0 {
		t.Fatalf("nil receiver released %d", n)
	}
	raw := &progressiveRawState{}
	if n := raw.resetBodyDownloadAfterResume(); n != 0 {
		t.Fatalf("empty state released %d", n)
	}
	raw.mu.Lock()
	defer raw.mu.Unlock()
	if raw.inFlight == nil || raw.bodyLeases == nil || raw.laneDownloadSince == nil {
		t.Fatal("reset must leave usable maps behind")
	}
}

// heightInFlightNoLock reads the claim map directly (caller holds raw.mu).
func (s *progressiveRawState) heightInFlightNoLock(h int64) bool {
	_, ok := s.inFlight[h]
	return ok
}
