// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package mempressure

import (
	"testing"
	"time"
)

func TestCombinedBudgetMatchesHostClass(t *testing.T) {
	const gib = int64(1) << 30
	two := CombinedBudgetBytes(2*gib, -1)
	if two > 2*gib*35/100 || two < 256<<20 {
		t.Fatalf("2 GiB budget=%d", two)
	}
	eight := CombinedBudgetBytes(8*gib, -1)
	if eight != 8*gib*35/100 {
		t.Fatalf("8 GiB budget=%d want 35%% (%d)", eight, 8*gib*35/100)
	}
	sixteen := CombinedBudgetBytes(16*gib, -1)
	if sixteen != 10752<<20 {
		t.Fatalf("16 GiB budget=%d want 10.5 GiB", sixteen)
	}
	thirtyTwo := CombinedBudgetBytes(32*gib, -1)
	if thirtyTwo != 22*gib {
		t.Fatalf("32 GiB budget=%d want 22 GiB", thirtyTwo)
	}
	four := CombinedBudgetBytes(4*gib, -1)
	if four != 4*gib*35/100 {
		t.Fatalf("4 GiB budget=%d want 35%%", four)
	}
	tight := CombinedBudgetBytes(32*gib, gib)
	if tight > gib {
		t.Fatalf("available 1 GiB must clamp the budget, got %d", tight)
	}
	if ProfileName(2*gib) != "low" || ProfileName(8*gib) != "balanced" || ProfileName(32*gib) != "high" {
		t.Fatalf("profiles %s %s %s", ProfileName(2*gib), ProfileName(8*gib), ProfileName(32*gib))
	}
}

func TestAvailableForBudgetKeepsOwnWorkingSet(t *testing.T) {
	const gib = int64(1) << 30
	// 32 GiB host, 3 GiB free, this node already holds 3 GiB. Available figures
	// exclude that 3 GiB, so the cap must add it back or the governor trims forever.
	budget := CombinedBudgetBytes(32*gib, AvailableForBudget(3*gib, 3*gib))
	if budget < 5*gib {
		t.Fatalf("budget %d collapsed under the node's own working set", budget)
	}
	raw := CombinedBudgetBytes(32*gib, 3*gib)
	if budget <= raw {
		t.Fatalf("counting own RSS did not raise the cap: with %d without %d", budget, raw)
	}
}

func TestFixedBytesTakesTheLargerView(t *testing.T) {
	const mib = int64(1) << 20
	// RSS view: 2100 MiB resident, 400 MiB of coins to spill, 100 MiB of garbage.
	if got := FixedBytes(2100*mib, 1300*mib, 400*mib, 100*mib); got != 1600*mib {
		t.Fatalf("rss view: got %d MiB want 1600", got/mib)
	}
	// Paged-out host: RSS reads low, the live heap still has to fit.
	if got := FixedBytes(600*mib, 1300*mib, 5*mib, 50*mib); got != 1295*mib {
		t.Fatalf("heap view: got %d MiB want 1295", got/mib)
	}
	if got := FixedBytes(100*mib, 50*mib, 500*mib, 0); got != 0 {
		t.Fatalf("more reclaimable than resident must not go negative, got %d", got)
	}
	if got := FixedBytes(-1, 0, -5, -5); got != 0 {
		t.Fatalf("unknown inputs: got %d", got)
	}
}

func TestFloorClaimLeavesWorkingRoom(t *testing.T) {
	const mib = int64(1) << 20
	if got := FloorClaim(0); got != ClaimFloor {
		t.Fatalf("empty process floor %d want %d", got, ClaimFloor)
	}
	if got := FloorClaim(400 * mib); got != 400*mib+ClaimFloor {
		t.Fatalf("small process keeps at least ClaimFloor of room, got %d MiB", got/mib)
	}
	if got := FloorClaim(2000 * mib); got != 2500*mib {
		t.Fatalf("large process keeps a quarter of room, got %d MiB", got/mib)
	}
}

// The numbers from the 8 GiB dual node: a 2.59 GiB machine budget, a testnet
// peer holding 3.45 GiB, and a mainnet process with 2.1 GiB resident, 1.3 GiB of
// it live heap, and almost nothing to spill. The share alone was under what the
// process holds. The floor is above it, so RSS is under the ceiling again.
func TestFloorClaimKeepsCeilingAboveFixedMemory(t *testing.T) {
	const mib = int64(1) << 20
	budget := CombinedBudgetBytes(7567*mib, AvailableForBudget(1500*mib, 2100*mib+3450*mib))
	share := DesiredClaim(budget, 2800*mib, 3450*mib, 2)
	rss, live := 2100*mib, 1330*mib
	if share >= rss {
		t.Fatalf("test premise: share %d MiB should be under RSS %d MiB", share/mib, rss/mib)
	}
	floor := FloorClaim(FixedBytes(rss, live, 2*mib, 60*mib))
	if floor <= rss {
		t.Fatalf("floor %d MiB must clear RSS %d MiB", floor/mib, rss/mib)
	}
	softBytes := floor * 3 / 4
	if got := levelFor(rss, rss-60*mib, softBytes, floor, LevelHard); got == LevelHard {
		t.Fatal("a process with nothing to spill must not sit at hard")
	}
	// Once there is a working set worth spilling, hard pressure still fires.
	grown := rss + 600*mib
	floor = FloorClaim(FixedBytes(grown, live+600*mib, 602*mib, 60*mib))
	if got := levelFor(grown, grown-60*mib, floor*3/4, floor, LevelOK); got != LevelHard {
		t.Fatalf("600 MiB of spillable coins over the floor must reach hard, got %v", got)
	}
}

func TestDesiredClaimSharesAndBorrows(t *testing.T) {
	const gib = int64(1) << 30
	budget := int64(2800) << 20
	fair := DesiredClaim(budget, 2800<<20, 0, 2)
	if fair != budget/2 {
		t.Fatalf("unset peer claims: got %d want fair %d", fair, budget/2)
	}
	borrow := DesiredClaim(budget, 2800<<20, 500<<20, 2)
	if borrow != budget-(500<<20) {
		t.Fatalf("borrow got %d", borrow)
	}
	capped := DesiredClaim(budget, gib, 0, 1)
	if capped != gib {
		t.Fatalf("operator cap got %d", capped)
	}
	solo := DesiredClaim(8*gib*35/100, 0, 0, 1)
	if solo != 8*gib*35/100 {
		t.Fatalf("solo got %d", solo)
	}
}

func TestStepClaimIsGradual(t *testing.T) {
	if got := StepClaim(0, 1000); got != 1000 {
		t.Fatalf("first claim %d", got)
	}
	if got := StepClaim(1000, 1030); got != 1000 {
		t.Fatalf("small swing should stick, got %d", got)
	}
	got := StepClaim(2800<<20, 1400<<20)
	if got >= 2800<<20 || got <= 1400<<20 {
		t.Fatalf("step should move part way, got %d", got)
	}
}

func TestCurrentWhenIdle(t *testing.T) {
	snap := Current()
	if snap.Level == "" {
		t.Fatal("level empty")
	}
	live, alloc, _, pause := heapAndGC()
	if live < 0 || alloc < 0 || pause < 0 {
		t.Fatalf("heap live=%d alloc=%d pause=%v", live, alloc, pause)
	}
}

func TestHoldSoftDelaysRestore(t *testing.T) {
	now := time.Now()
	next, at := holdSoft(LevelSoft, LevelOK, time.Time{}, now)
	if next != LevelSoft || at.IsZero() {
		t.Fatalf("cooldown should hold soft, next=%v at=%v", next, at)
	}
	next, _ = holdSoft(LevelSoft, LevelOK, now, now.Add(levelRelax+time.Second))
	if next != LevelOK {
		t.Fatalf("after cooldown want ok, got %v", next)
	}
	next, _ = holdSoft(LevelHard, LevelOK, time.Time{}, now)
	if next != LevelOK {
		t.Fatalf("hard must not be held, got %v", next)
	}
	next, _ = holdSoft(LevelOK, LevelHard, now, now)
	if next != LevelHard {
		t.Fatalf("entering hard must be immediate, got %v", next)
	}
}
