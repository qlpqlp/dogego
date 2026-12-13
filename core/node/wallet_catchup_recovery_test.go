// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

func resetWalletBodyProgressForTest() {
	walletBodyProgress.mu.Lock()
	walletBodyProgress.height = 0
	walletBodyProgress.at = time.Time{}
	walletBodyProgress.mu.Unlock()
}

func resetWalletFirstProgressForTest() {
	walletFirstProgress.mu.Lock()
	walletFirstProgress.through = 0
	walletFirstProgress.at = time.Time{}
	walletFirstProgress.mu.Unlock()
}

func TestWalletCatchUpScanEndFollowsNearTipChainActive(t *testing.T) {
	if got := walletCatchUpScanEnd(6_414_654, 6_414_674); got != 6_414_674 {
		t.Fatalf("scan end=%d want chainActive when the UTXO cache loaded ~20 blocks past contiguous", got)
	}
	if got := walletCatchUpScanEnd(6_414_654, 6_414_654); got != 6_414_654 {
		t.Fatalf("scan end=%d want contiguous when chainActive matches", got)
	}
	if got := walletCatchUpScanEnd(100, 200); got != 100 {
		t.Fatalf("scan end=%d want contiguous when chainActive is more than the tip-lag window ahead", got)
	}
	if got := walletCatchUpScanEnd(-1, 50); got != -1 {
		t.Fatalf("scan end=%d want contiguous unknown (caller waits)", got)
	}
}

func TestWalletCatchUpToleratesTipChurn(t *testing.T) {
	tip := int64(6_000_000)
	if ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(tip, tip-walletCatchUpScanGap) {
		t.Fatal("a body gap inside the scan window must not block history scan")
	}
	if ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(tip, tip-1) {
		t.Fatal("one block arriving mid-scan must not block history scan")
	}
	if ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(tip, tip-400) {
		t.Fatal("a few hundred blocks still downloading after sleep must not block history scan")
	}
	if !ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(tip, tip-walletCatchUpScanGap-1) {
		t.Fatal("a gap beyond the scan window must still defer to body download")
	}
	if !ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(tip, 400_000) {
		t.Fatal("body IBD must keep history scan deferred")
	}
}

func TestWalletCatchUpFailsForwardOnFrozenBodies(t *testing.T) {
	tip := int64(6_000_000)
	stuck := tip - 500
	if walletCatchUpShouldFailForward(tip, stuck, walletCatchUpBodyStallAfter/2) {
		t.Fatal("history must keep waiting while the gap is still young")
	}
	if !walletCatchUpShouldFailForward(tip, stuck, walletCatchUpBodyStallAfter) {
		t.Fatal("a frozen frontier near the tip must not stall wallet history forever")
	}
	if walletCatchUpShouldFailForward(tip, 400_000, time.Hour) {
		t.Fatal("ordinary body IBD must not trigger fail-forward")
	}
	if walletCatchUpShouldFailForward(tip, tip, time.Hour) {
		t.Fatal("no gap means nothing to fail forward past")
	}
}

func TestWalletCatchUpBodyProgressResetsFrozenTimer(t *testing.T) {
	resetWalletBodyProgressForTest()
	if d := walletCatchUpNoteBodyProgress(100); d != 0 {
		t.Fatalf("first sample frozen=%s want 0", d)
	}
	walletBodyProgress.mu.Lock()
	walletBodyProgress.at = time.Now().Add(-10 * time.Minute)
	walletBodyProgress.mu.Unlock()

	if d := walletCatchUpNoteBodyProgress(100); d < 10*time.Minute {
		t.Fatalf("frozen=%s want >= 10m with an unchanged contiguous tip", d)
	}
	if d := walletCatchUpNoteBodyProgress(101); d != 0 {
		t.Fatalf("frozen=%s want 0 after the contiguous tip advanced", d)
	}
}

func TestSecondaryIndexYieldReleasesAfterWalletStalls(t *testing.T) {
	resetWalletFirstProgressForTest()
	t.Cleanup(resetWalletFirstProgressForTest)

	through := int64(5)
	walletThrough := func() int64 { return through }
	if !ShouldDeferSecondaryIndexUntilWallet(walletThrough, 10) {
		t.Fatal("a wallet behind the contiguous tip must still come first")
	}
	walletFirstProgress.mu.Lock()
	walletFirstProgress.at = time.Now().Add(-indexWalletFirstStallTimeout - time.Minute)
	walletFirstProgress.mu.Unlock()

	if ShouldDeferSecondaryIndexUntilWallet(walletThrough, 10) {
		t.Fatal("a wallet whose cursor stopped moving must not freeze indexes forever")
	}
	through = 6
	if !ShouldDeferSecondaryIndexUntilWallet(walletThrough, 10) {
		t.Fatal("wallet progress must restore wallet-first index ordering")
	}
}
