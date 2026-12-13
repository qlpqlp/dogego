// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"strings"
	"testing"
)

func TestSyncStatusLineNotUpToDateWhenBodiesLag(t *testing.T) {
	line := SyncStatusLine("full", "block_chain_connected", 4000, 0, 0.01, 4000, "", 0)
	if line == "Up to date" || line == "" {
		t.Fatalf("got %q", line)
	}
	if !strings.Contains(line, "Synchronizing blocks") || !strings.Contains(line, "behind") {
		t.Fatalf("got %q", line)
	}
}

func TestDogeGoSyncPhaseForwardWhenContiguousLags(t *testing.T) {
	if p := DogeGoSyncPhase("full", 4000, 4000, 9, false); p != "forward_block_ibd" {
		t.Fatalf("phase %q want forward_block_ibd", p)
	}
}

func TestBlocksBehindHeadersUsesContiguous(t *testing.T) {
	if b := BlocksBehindHeaders(100, 100, 9); b != 91 {
		t.Fatalf("behind %d want 91", b)
	}
}

func TestRemainingDownloadBlocksIgnoresChainActive(t *testing.T) {
	// Live bug: remaining showed tip−chainActive (~full tip) while bodies were already mid-chain.
	if got := RemainingDownloadBlocks(6_376_391, 3_266_606); got != 3_109_785 {
		t.Fatalf("download remain %d want 3109785", got)
	}
	if got := SyncETABlocksBehind(6_376_391, 46_102, 3_266_606); got != 3_109_785 {
		t.Fatalf("ETA remain %d want body lag, not chainActive lag", got)
	}
	if got := SyncETABlocksBehind(100, 40, 100); got != 60 {
		t.Fatalf("bodies caught up: ETA remain %d want connect lag 60", got)
	}
}

func TestHeadersSyncProgress(t *testing.T) {
	if p := HeadersSyncProgress(369886, 1); p <= 0 || p >= 1 {
		t.Fatalf("mid-IBD progress %v want (0,1)", p)
	}
	if HeadersSyncProgress(100, 100) != 1 {
		t.Fatal("caught up should be 1")
	}
}

func TestSyncHealthNotHealthyWhenBodiesFarBehind(t *testing.T) {
	health, ok := SyncHealthAssessment("block_chain_connected", 4000, 4000, 3000, 0, 0, "", false)
	if health == "healthy" && ok {
		t.Fatalf("health %q ok=%v want not healthy when behind>>32", health, ok)
	}
}

func TestSyncHealthNearTipIsNotStalled(t *testing.T) {
	health, ok := SyncHealthAssessment("forward_block_ibd", 6_413_814, 6_413_814, 591, 0, 0, "", false)
	if health != "syncing" || !ok {
		t.Fatalf("health %q ok=%v want syncing at live tip (stale behind metric)", health, ok)
	}
	health, ok = SyncHealthAssessment("block_chain_connected", 6_413_814, 6_413_814, 0, 9, 0, "", false)
	if health != "healthy" || !ok {
		t.Fatalf("health %q ok=%v want healthy when caught up", health, ok)
	}
}

func TestSyncHealthForwardIBDActiveWhenHeadersPaused(t *testing.T) {
	health, ok := SyncHealthAssessment("forward_block_ibd", 534_000, 616, 533_000, 0.5, 0, "stale tip", true)
	if health != "forward_ibd_active" || !ok {
		t.Fatalf("health %q ok=%v want forward_ibd_active during deep body IBD", health, ok)
	}
}
