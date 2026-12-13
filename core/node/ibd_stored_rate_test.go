// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

// TestStagedBlockStoreFeedsIBDRateCounters covers the staged body IBD path: the batch that
// fetched a body returns before the drain loop writes it, so without an explicit hook the
// stored-block counters stay at zero and every rate, ETA and stall clock derived from them
// reads as if the node had downloaded nothing.
func TestStagedBlockStoreFeedsIBDRateCounters(t *testing.T) {
	var s progressiveRawState
	registerActiveRawSync(&s)
	t.Cleanup(func() { activeRawSync.Store(nil) })

	noteStagedBlockStored(4)

	s.mu.Lock()
	stored := s.blocksStoredIBD
	lastAt := s.lastStoredAt
	s.mu.Unlock()
	if stored != 4 {
		t.Fatalf("blocksStoredIBD=%d want 4 after a staged drain", stored)
	}
	if lastAt.IsZero() {
		t.Fatal("lastStoredAt must advance so the stall clocks do not read as a dead download")
	}

	snap := s.snapshot()
	if got, _ := snap["blocks_stored_ibd"].(int64); got != 4 {
		t.Fatalf("snapshot blocks_stored_ibd=%v want 4", snap["blocks_stored_ibd"])
	}
	if _, ok := snap["last_block_stored_at"]; !ok {
		t.Fatal("snapshot must expose last_block_stored_at once bodies reach disk")
	}
}

func TestStagedBlockStoreIsSafeWithoutRegisteredSync(t *testing.T) {
	activeRawSync.Store(nil)
	noteStagedBlockStored(1) // must not panic before the node wires its sync state
}

func TestNoteBlocksStoredBuildsRateWindow(t *testing.T) {
	var s progressiveRawState
	registerActiveRawSync(&s)
	t.Cleanup(func() { activeRawSync.Store(nil) })

	noteStagedBlockStored(100)
	s.mu.Lock()
	// Backdate the first sample so the window is long enough to yield a rate.
	if len(s.rateSamples) > 0 {
		s.rateSamples[0].at = time.Now().Add(-2 * time.Minute)
		s.rateSamples[0].cum = 0
	}
	s.mu.Unlock()
	noteStagedBlockStored(100)

	s.mu.Lock()
	rate := s.recentBlocksPerMinuteLocked()
	s.mu.Unlock()
	if rate <= 0 {
		t.Fatalf("recent blk/min=%v want > 0 once staged drains are recorded", rate)
	}
}
