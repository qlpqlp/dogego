// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package mining

import (
	"sync"
	"sync/atomic"
	"time"
)

// hashrateWindow is the bucket length of the rolling local hashrate. Snapshot blends the
// finished bucket with the running one so the rate is smooth across bucket edges.
const hashrateWindow = 8 * time.Second

// hashrateStale is how long without a NoteHashes call before the rate reads 0.
// Workers flush every few dozen hashes, so a longer silence means the search stopped.
const hashrateStale = 3 * hashrateWindow

var (
	hashesTotal atomic.Uint64
	blocksFound atomic.Uint64

	rateMu       sync.Mutex
	curStart     time.Time
	curHashes    uint64
	prevHashes   uint64
	prevDuration time.Duration
	lastNote     time.Time
)

// NoteHashes records hashes attempted by the in-process miner (CPU or GPU). Hashers call
// it while a search is running (per worker batch, per GPU batch) so the dashboard shows a
// live rate instead of waiting for the whole nonce range or a template change.
func NoteHashes(n uint64) {
	if n == 0 {
		return
	}
	hashesTotal.Add(n)
	now := time.Now()
	rateMu.Lock()
	defer rateMu.Unlock()
	if curStart.IsZero() || now.Sub(lastNote) > hashrateStale {
		curStart = now
		curHashes = 0
		prevHashes = 0
		prevDuration = 0
	} else if el := now.Sub(curStart); el >= hashrateWindow {
		prevHashes = curHashes
		prevDuration = el
		curStart = now
		curHashes = 0
	}
	curHashes += n
	lastNote = now
}

// NoteBlockFound records a block the in-process miner submitted successfully.
func NoteBlockFound() {
	blocksFound.Add(1)
}

// Snapshot returns a short-window local hashrate plus lifetime hashes and blocks found.
func Snapshot() (hashrateHs float64, totalHashes, found uint64) {
	totalHashes = hashesTotal.Load()
	found = blocksFound.Load()
	now := time.Now()
	rateMu.Lock()
	defer rateMu.Unlock()
	if curStart.IsZero() || now.Sub(lastNote) > hashrateStale {
		return 0, totalHashes, found
	}
	hashes := curHashes + prevHashes
	dur := now.Sub(curStart) + prevDuration
	if dur < time.Second {
		dur = time.Second
	}
	if hashes == 0 {
		return 0, totalHashes, found
	}
	hashrateHs = float64(hashes) / dur.Seconds()
	return hashrateHs, totalHashes, found
}

// resetStatsForTest clears the rolling window (test-only helper).
func resetStatsForTest() {
	rateMu.Lock()
	defer rateMu.Unlock()
	curStart = time.Time{}
	curHashes = 0
	prevHashes = 0
	prevDuration = 0
	lastNote = time.Time{}
	hashesTotal.Store(0)
	blocksFound.Store(0)
}
