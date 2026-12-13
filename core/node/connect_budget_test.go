// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

// primeConnectBudget rewinds the sampler one window into the past so the next
// observation measures exactly storedDelta blocks of download progress.
func primeConnectBudget(slice int, sampleHeight, storedDelta int64, lastAdvance time.Time) {
	connectBudget.mu.Lock()
	defer connectBudget.mu.Unlock()
	connectBudget.slice = slice
	connectBudget.sampleAt = time.Now().Add(-2 * connectBudgetSampleWindow)
	connectBudget.sampleHeight = sampleHeight - storedDelta
	connectBudget.lastAdvance = lastAdvance
	connectBudget.pausedUntil = time.Time{}
}

func TestConnectBudgetShrinksWhenDownloadFallsBehind(t *testing.T) {
	t.Cleanup(connectBudgetReset)
	connectBudgetReset()
	bs := testBodyIBDBlockStoreCtx(t, 5_000, 2_000, 10)
	cont := bs.ContiguousRawHeight()

	start := connectBudgetSlice(bs)
	primeConnectBudget(start, cont, 0, time.Now())
	connectBudgetObserve(bs)

	if got := connectBudgetSlice(bs); got >= start {
		t.Fatalf("replay slice %d want < %d once stored blk/min collapsed", got, start)
	}
}

func TestConnectBudgetGrowsWhileDownloadHoldsTarget(t *testing.T) {
	t.Cleanup(connectBudgetReset)
	connectBudgetReset()
	bs := testBodyIBDBlockStoreCtx(t, 5_000, 2_000, 10)
	cont := bs.ContiguousRawHeight()

	start := connectBudgetSlice(bs)
	// Far above any height target, so download is clearly not being starved.
	primeConnectBudget(start, cont, cont, time.Now())
	connectBudgetObserve(bs)

	if got := connectBudgetSlice(bs); got <= start {
		t.Fatalf("replay slice %d want > %d while download holds its target", got, start)
	}
}

func TestConnectBudgetPausesReplayAfterSustainedCollapse(t *testing.T) {
	t.Cleanup(connectBudgetReset)
	connectBudgetReset()
	bs := testBodyIBDBlockStoreCtx(t, 5_000, 2_000, 10)
	cont := bs.ContiguousRawHeight()

	for i := 0; i < 12; i++ {
		slice, _, _ := ConnectBudgetStatus()
		primeConnectBudget(slice, cont, 0, time.Now())
		connectBudgetObserve(bs)
	}
	if slice, _, paused := ConnectBudgetStatus(); !paused || slice != 0 {
		t.Fatalf("budget slice=%d paused=%v want a full pause after repeated collapse", slice, paused)
	}
	if got := connectBudgetSlice(bs); got != 0 {
		t.Fatalf("replay slice %d want 0 while paused (download owns the disk)", got)
	}
	if iv := connectBudgetPollInterval(); iv < time.Second {
		t.Fatalf("poll interval %s want a slow loop while paused", iv)
	}
}

func TestConnectBudgetResumesWhenDownloadItselfIsStalled(t *testing.T) {
	t.Cleanup(connectBudgetReset)
	connectBudgetReset()
	bs := testBodyIBDBlockStoreCtx(t, 5_000, 2_000, 10)
	cont := bs.ContiguousRawHeight()

	// Nothing stored for far longer than a download stall takes to detect: replay is
	// not the bottleneck, so it must not sit idle beside a frozen contiguous tip.
	primeConnectBudget(0, cont, 0, time.Now().Add(-4*connectBudgetStalledDownloadAfter))
	connectBudgetObserve(bs)

	if got := connectBudgetSlice(bs); got <= 0 {
		t.Fatalf("replay slice %d want > 0 when download is stalled on its own", got)
	}
	if _, _, paused := ConnectBudgetStatus(); paused {
		t.Fatal("a stalled download must not keep replay paused")
	}
}
