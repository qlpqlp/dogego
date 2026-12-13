// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import "testing"

func TestShareClaimNeverGoesUnderTheFloor(t *testing.T) {
	const mib = int64(1) << 20
	// Live: mainnet's share of the 8 GiB dual-node budget stepped down to
	// 870 MiB while the process needed about 2.6 GiB.
	next, held := shareClaim(1400*mib, 600*mib, 2600*mib, 2800*mib)
	if next != 2600*mib || !held {
		t.Fatalf("got %d MiB held=%v, want the 2600 MiB floor", next/mib, held)
	}
	// The floor applies on the first claim too.
	next, held = shareClaim(0, 300*mib, 900*mib, 2800*mib)
	if next != 900*mib || !held {
		t.Fatalf("first claim got %d MiB held=%v", next/mib, held)
	}
}

func TestShareClaimFollowsTheBudgetAboveTheFloor(t *testing.T) {
	const mib = int64(1) << 20
	next, held := shareClaim(4000*mib, 2000*mib, 900*mib, 0)
	if held || next >= 4000*mib || next <= 2000*mib {
		t.Fatalf("got %d MiB held=%v, want a gradual step down", next/mib, held)
	}
	// Peers fill the whole budget (desired 0): walk down to the floor, do not
	// keep the claim made while this process ran alone.
	next, _ = shareClaim(4000*mib, 0, 900*mib, 0)
	if next >= 4000*mib || next < 900*mib {
		t.Fatalf("got %d MiB, want a step from 4000 toward the 900 floor", next/mib)
	}
}

func TestShareClaimKeepsExplicitCeiling(t *testing.T) {
	const mib = int64(1) << 20
	next, held := shareClaim(1000*mib, 500*mib, 3500*mib, 2800*mib)
	if next != 2800*mib || held {
		t.Fatalf("got %d MiB held=%v, want the explicit 2800 MiB ceiling", next/mib, held)
	}
}

func TestHeapGuardCanReclaim(t *testing.T) {
	if heapGuardCanReclaim(hardFlushMinWorkingSet-1, true) {
		t.Fatal("a small working set is not worth a flush")
	}
	if !heapGuardCanReclaim(hardFlushMinWorkingSet, true) {
		t.Fatal("a large disk-backed working set can be flushed")
	}
	if heapGuardCanReclaim(hardFlushMinWorkingSet*4, false) {
		t.Fatal("no disk chainstate, nothing to flush to")
	}
}

func TestReclaimableMemoryBytesNilStores(t *testing.T) {
	if got := reclaimableMemoryBytes(nil, true, nil); got != 0 {
		t.Fatalf("got %d", got)
	}
}
