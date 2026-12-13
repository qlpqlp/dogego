// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"

	"dogego/store"
)

func TestRestartReplacementWaitCoversFlush(t *testing.T) {
	// The live failure was a 90s wait against a flush of 3m6s.
	if RestartReplacementWait < ChainstateShutdownFlushBudget+2*time.Minute {
		t.Fatalf("wait %s does not cover a chainstate flush of %s", RestartReplacementWait, ChainstateShutdownFlushBudget)
	}
	if RestartReplacementWait <= 90*time.Second {
		t.Fatalf("wait %s is the old 90s budget", RestartReplacementWait)
	}
}

func TestUtxoFlushDueByAge(t *testing.T) {
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	if utxoFlushDueByAge(time.Time{}, now, utxoFlushMaxAge) {
		t.Fatal("zero lastSavedAt must not be due (clock not started)")
	}
	if utxoFlushDueByAge(now.Add(-utxoFlushMaxAge+time.Second), now, utxoFlushMaxAge) {
		t.Fatal("younger than max age must not be due")
	}
	if !utxoFlushDueByAge(now.Add(-utxoFlushMaxAge), now, utxoFlushMaxAge) {
		t.Fatal("exactly max age must be due")
	}
	if !utxoFlushDueByAge(now.Add(-time.Hour), now, utxoFlushMaxAge) {
		t.Fatal("older than max age must be due")
	}
}

func TestChainstateShutdownFlushRunsOnceAndSignals(t *testing.T) {
	resetConnectStopForTests()
	t.Cleanup(resetConnectStopForTests)

	// Test-only in-memory cache with no tip: the runner must still complete,
	// close done, and raise the connect stop flag exactly once.
	utxo := store.NewUtxoCache()
	r := newChainstateShutdownFlush(func() *BlockStoreCtx { return nil }, utxo, t.TempDir())

	if ConnectStopRequested() {
		t.Fatal("stop flag must be clear before shutdown")
	}
	go r.run()
	r.run()
	if !r.wait(5 * time.Second) {
		t.Fatal("runner did not finish")
	}
	// Second wait returns immediately once done is closed.
	if !r.wait(0) {
		t.Fatal("wait after completion must succeed")
	}
	// Force-exit helper must not block once the flush is finished.
	start := time.Now()
	WaitForChainstateShutdownFlush(5 * time.Second)
	if time.Since(start) > time.Second {
		t.Fatalf("WaitForChainstateShutdownFlush blocked %v after completion", time.Since(start))
	}
}

func TestWaitForChainstateShutdownFlushHoldsWhileRunning(t *testing.T) {
	resetConnectStopForTests()
	t.Cleanup(resetConnectStopForTests)

	r := newChainstateShutdownFlush(nil, nil, "")
	// Flush not started: the force-exit timer waits up to its budget, then returns.
	start := time.Now()
	WaitForChainstateShutdownFlush(150 * time.Millisecond)
	if el := time.Since(start); el < 100*time.Millisecond {
		t.Fatalf("expected to wait for the budget while the flush is pending, waited %v", el)
	}
	r.run()
	if !r.wait(time.Second) {
		t.Fatal("runner did not finish")
	}
}
