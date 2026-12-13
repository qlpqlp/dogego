// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "sync/atomic"

// activeRawSync is the live body-download state. Ahead bodies are staged in RAM and
// written by the drain loop well after the getdata batch that fetched them finished,
// so the write path needs a way back to the IBD counters.
var activeRawSync atomic.Pointer[progressiveRawState]

// registerActiveRawSync publishes the body-download state for the staged write path.
func registerActiveRawSync(s *progressiveRawState) {
	activeRawSync.Store(s)
}

// currentRAMPressureLevel returns 0=ok, 1=soft, 2=hard from the live mempressure governor.
func currentRAMPressureLevel() int {
	s := activeRawSync.Load()
	if s == nil {
		return 0
	}
	s.mu.Lock()
	n := s.ramPressureLevel
	s.mu.Unlock()
	return n
}

// noteStagedBlockStored records staged bodies reaching disk. finishBatch cannot see these
// writes: it returns as soon as the payload is parked in RAM. Without this, blocks_stored_ibd
// stays at zero for an entire staged IBD, so blk/min, the sync ETA, and the stall clocks keyed
// on lastStoredAt all read as if nothing had been downloaded since startup.
func noteStagedBlockStored(n int) {
	if n <= 0 {
		return
	}
	s := activeRawSync.Load()
	if s == nil {
		return
	}
	s.mu.Lock()
	s.noteBlocksStoredLocked(n)
	s.mu.Unlock()
}
