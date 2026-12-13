// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"sync"
	"time"

	"dogego/applog"
)

// Core runs validation alongside block download, but DogeGo's ConnectBlock replay and its
// getdata lanes share one disk. Running both flat out collapsed stored blk/min, so connect
// gets a budget instead of a fixed batch: it grows while stored blk/min holds the
// height-adaptive target and shrinks (to zero) as soon as download falls behind it.
const (
	// connectBudgetSampleWindow is the minimum span for a stored blk/min reading.
	connectBudgetSampleWindow = 6 * time.Second
	// connectBudgetMinSlice is the smallest useful ConnectBlock batch per wake.
	connectBudgetMinSlice = 4
	// connectBudgetMaxSlice caps the batch once assumevalid has buried the replay range.
	connectBudgetMaxSlice = 1024
	// connectBudgetMaxSliceScripts applies while script checks still run on the replay
	// frontier: each block is orders of magnitude more expensive, so the batch stays tiny.
	connectBudgetMaxSliceScripts = 16
	// connectBudgetStalledSlice is used when the contiguous tip is frozen: download is not
	// using the disk, so replay should not idle beside it.
	connectBudgetStalledSlice = 64
	// connectBudgetPauseFor stops replay entirely after download throughput collapses.
	connectBudgetPauseFor = 20 * time.Second
	// connectBudgetStalledDownloadAfter decides that a frozen contiguous tip is a download
	// stall rather than connect contention.
	connectBudgetStalledDownloadAfter = 60 * time.Second
	// connectBudgetLogInterval debounces the budget line on the console.
	connectBudgetLogInterval = 60 * time.Second
)

// connectLiveTipTolerance is how many blocks the stored body frontier may trail the header
// tip before ConnectBlock replay is treated as competing with getdata for the disk. On a live
// chain new headers arrive every minute, so "bodies == header tip" is never true for long;
// treating a 1-block lead as body IBD throttled a multi-million-block replay to a crawl.
const connectLiveTipTolerance = 32

// bodiesBehindForConnect is BodiesBehindHeaders with live-tip tolerance, used only to decide
// whether connect replay must yield to body download.
func bodiesBehindForConnect(bs *BlockStoreCtx) bool {
	if !BodiesBehindHeaders(bs) {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return true
	}
	cont := bs.EffectiveContiguousForIBD(-1)
	if cont < 0 {
		return true
	}
	return tip-cont > connectLiveTipTolerance
}

type connectBudgetGovernor struct {
	mu           sync.Mutex
	slice        int
	sampleAt     time.Time
	sampleHeight int64
	lastAdvance  time.Time
	bpm          float64
	pausedUntil  time.Time
	lastLog      time.Time
}

var connectBudget connectBudgetGovernor

func connectBudgetMaxSliceFor(bs *BlockStoreCtx) int {
	if connectFrontierScriptsEnabled(bs) {
		return connectBudgetMaxSliceScripts
	}
	return connectBudgetMaxSlice
}

func clampConnectSlice(n, max int) int {
	if max < connectBudgetMinSlice {
		max = connectBudgetMinSlice
	}
	if n < connectBudgetMinSlice {
		return connectBudgetMinSlice
	}
	if n > max {
		return max
	}
	return n
}

// connectBudgetObserve samples contiguous body progress and resizes the replay batch.
// Call once per connect worker wake while bodies lag headers.
func connectBudgetObserve(bs *BlockStoreCtx) {
	if bs == nil {
		return
	}
	cont := bs.ContiguousRawHeight()
	if cont < 0 {
		return
	}
	now := time.Now()
	max := connectBudgetMaxSliceFor(bs)

	connectBudget.mu.Lock()
	defer connectBudget.mu.Unlock()
	g := &connectBudget
	if g.sampleAt.IsZero() {
		g.sampleAt, g.sampleHeight, g.lastAdvance = now, cont, now
		g.slice = clampConnectSlice(g.slice, max)
		return
	}
	elapsed := now.Sub(g.sampleAt)
	if elapsed < connectBudgetSampleWindow {
		return
	}
	delta := cont - g.sampleHeight
	g.sampleAt, g.sampleHeight = now, cont
	if delta > 0 {
		g.lastAdvance = now
	} else {
		delta = 0
	}
	g.bpm = float64(delta) / elapsed.Minutes()
	target := ibdThroughputTargetBPMForHeight(cont)

	prev := g.slice
	switch {
	case delta == 0 && now.Sub(g.lastAdvance) >= connectBudgetStalledDownloadAfter:
		// Nothing is being stored at all. Replay is not the bottleneck here, and leaving
		// the disk idle while download recovery runs only delays chainstate further.
		g.slice = clampConnectSlice(connectBudgetStalledSlice, max)
		g.pausedUntil = time.Time{}
	case g.bpm >= target:
		// Download is meeting its target at the current batch: spend the leftover I/O.
		g.slice = clampConnectSlice(g.slice*2, max)
		g.pausedUntil = time.Time{}
	case g.bpm >= target*0.75:
		g.slice = clampConnectSlice(g.slice, max)
	default:
		if next := g.slice / 2; next >= connectBudgetMinSlice {
			g.slice = next
		} else {
			g.slice = 0
			g.pausedUntil = now.Add(connectBudgetPauseFor)
		}
	}
	if g.slice != prev && time.Since(g.lastLog) >= connectBudgetLogInterval {
		g.lastLog = time.Now()
		applog.Debug("utxo", fmt.Sprintf("connect budget %d → %d blocks/wake (stored %.0f/min, target %.0f @ h=%d)",
			prev, g.slice, g.bpm, target, cont))
	}
}

// connectBudgetSlice is how many blocks ConnectBlock may replay on this wake.
// Zero means download owns the disk right now.
func connectBudgetSlice(bs *BlockStoreCtx) int {
	now := time.Now()
	max := connectBudgetMaxSliceFor(bs)
	connectBudget.mu.Lock()
	defer connectBudget.mu.Unlock()
	g := &connectBudget
	if !g.pausedUntil.IsZero() {
		if now.Before(g.pausedUntil) {
			return 0
		}
		// Re-probe with the smallest batch; growth resumes only if download holds target.
		g.pausedUntil = time.Time{}
		g.slice = connectBudgetMinSlice
	}
	g.slice = clampConnectSlice(g.slice, max)
	return g.slice
}

// connectBudgetPollInterval paces the catch-up worker. Waking every 100ms to replay four
// blocks is itself disk pressure, so a small budget also means a slower loop.
func connectBudgetPollInterval() time.Duration {
	now := time.Now()
	connectBudget.mu.Lock()
	defer connectBudget.mu.Unlock()
	g := &connectBudget
	if !g.pausedUntil.IsZero() && now.Before(g.pausedUntil) {
		return 2 * time.Second
	}
	switch {
	case g.slice >= 64:
		return 100 * time.Millisecond
	case g.slice >= 16:
		return 250 * time.Millisecond
	default:
		return 500 * time.Millisecond
	}
}

// connectBudgetReset clears throttling when body download is no longer in the picture
// (post-download replay owns the disk and runs at full speed).
func connectBudgetReset() {
	connectBudget.mu.Lock()
	defer connectBudget.mu.Unlock()
	g := &connectBudget
	g.slice = 0
	g.sampleAt = time.Time{}
	g.sampleHeight = 0
	g.lastAdvance = time.Time{}
	g.bpm = 0
	g.pausedUntil = time.Time{}
	g.lastLog = time.Time{}
}

// ConnectBudgetStatus reports the live replay budget for diagnostics.
func ConnectBudgetStatus() (slice int, storedBPM float64, paused bool) {
	connectBudget.mu.Lock()
	defer connectBudget.mu.Unlock()
	g := &connectBudget
	paused = !g.pausedUntil.IsZero() && time.Now().Before(g.pausedUntil)
	if paused {
		return 0, g.bpm, true
	}
	return g.slice, g.bpm, false
}
