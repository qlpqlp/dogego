// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package mempressure

import (
	"runtime/debug"
	"testing"
)

func TestLevelForIgnoresCollectibleHeap(t *testing.T) {
	const gib = int64(1) << 30
	capB := 9 * gib / 2 // 4.5 GiB
	soft := capB * 3 / 4
	// Live NUCBOX: RSS 4.1 GiB but only ~3.0 GiB after uncollected garbage.
	if got := levelFor(41*gib/10, 3*gib, soft, capB, LevelOK); got != LevelOK {
		t.Fatalf("GC slack tripped soft: %v", got)
	}
	if got := levelFor(41*gib/10, soft, soft, capB, LevelOK); got != LevelSoft {
		t.Fatalf("real pressure at soft line: %v", got)
	}
	if got := levelFor(capB, gib, soft, capB, LevelOK); got != LevelHard {
		t.Fatalf("raw RSS at cap must be hard: %v", got)
	}
	if got := levelFor(41*gib/10, soft-capB/40, soft, capB, LevelSoft); got != LevelSoft {
		t.Fatalf("inside the exit margin should stay soft: %v", got)
	}
	if got := levelFor(41*gib/10, soft-capB/10, soft, capB, LevelSoft); got != LevelOK {
		t.Fatalf("below the exit margin should clear: %v", got)
	}
	if collectibleHeapBytes() < 0 {
		t.Fatal("collectible heap must not be negative")
	}
}

func TestCapBytesForTotal(t *testing.T) {
	if CapBytesForTotal(0) != 0 {
		t.Fatal("zero total")
	}
	const total int64 = 32 << 30 // 32 GiB
	SetConfiguredCapBytes(0)
	got := CapBytesForTotal(total)
	want := total * int64(CapPercent) / 100
	if got != want {
		t.Fatalf("cap=%d want %d", got, want)
	}
}

func TestConfiguredCapBytesClampsGovernor(t *testing.T) {
	const total int64 = 64 << 30 // 64 GiB
	const explicit int64 = 2 << 30
	SetConfiguredCapBytes(explicit)
	defer SetConfiguredCapBytes(0)
	got := CapBytesForTotal(total)
	if got != explicit {
		t.Fatalf("cap=%d want explicit %d (must not rise to CapPercent of RAM)", got, explicit)
	}
}

func TestMemoryLimitStaysAboveLiveHeap(t *testing.T) {
	const mib = int64(1) << 20
	// Room under the cap: the usual 90%.
	if got := memoryLimitFor(4000*mib, 1000*mib); got != 3600*mib {
		t.Fatalf("got %d MiB want 3600", got/mib)
	}
	// Live on the 8 GiB dual node: 0.85 GiB ceiling, 1.3 GiB live heap. A limit
	// of 0.77 GiB cannot be met and kept the collector at 35% to 50% of the CPU.
	got := memoryLimitFor(870*mib, 1330*mib)
	if got <= 1330*mib {
		t.Fatalf("limit %d MiB is under the live heap", got/mib)
	}
	if got != 1330*mib+1330*mib/4 {
		t.Fatalf("limit %d MiB want live plus a quarter", got/mib)
	}
	if got := memoryLimitFor(4000*mib, 0); got != 3600*mib {
		t.Fatalf("unknown live heap: got %d MiB", got/mib)
	}
	if got := memoryLimitFor(0, 1000*mib); got != 0 {
		t.Fatalf("no cap: got %d", got)
	}
	if heapLiveBytes() < 0 {
		t.Fatal("live heap must not be negative")
	}
}

// One real governor poll of this test process. The budget callback offers a
// share far under what the process holds (the dual-node case). The poll must
// hand the callback a floor above RSS, and with that floor the process is not
// at hard and the Go limit is not under its live heap.
func TestPollWithTinyShareDoesNotPinHard(t *testing.T) {
	if systemTotalMemoryBytes() <= 0 || processRSSBytes() <= 0 {
		t.Skip("host RAM or process RSS not readable on this platform")
	}
	prevLimit := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(prevLimit)
	SetConfiguredCapBytes(0)
	var gotRSS, gotFloor int64
	SetShareCap(func(rss, total, floor int64) int64 {
		gotRSS, gotFloor = rss, floor
		share := int64(8 << 20)
		if share < floor {
			share = floor
		}
		return share
	})
	// Later tests in this package must not inherit the tiny share.
	defer SetShareCap(func(rss, total, floor int64) int64 { return 0 })

	var applied []int
	st := &state{hooks: Hooks{SetLevel: func(l int) { applied = append(applied, l) }}}
	st.poll()

	if gotFloor <= gotRSS {
		t.Fatalf("floor %d must clear RSS %d when nothing is reclaimable", gotFloor, gotRSS)
	}
	if st.capBytes != gotFloor {
		t.Fatalf("cap %d want the floor %d", st.capBytes, gotFloor)
	}
	if st.level == LevelHard {
		t.Fatalf("process with nothing to spill is at hard (rss %d cap %d)", st.rss, st.capBytes)
	}
	if limit, live := debug.SetMemoryLimit(-1), heapLiveBytes(); limit < live {
		t.Fatalf("Go memory limit %d is under the live heap %d", limit, live)
	}
}

func TestLevelName(t *testing.T) {
	if levelName(LevelOK) != "ok" || levelName(LevelSoft) != "soft" || levelName(LevelHard) != "hard" {
		t.Fatal(levelName(LevelOK), levelName(LevelSoft), levelName(LevelHard))
	}
}

func TestMinDBCacheMB(t *testing.T) {
	if g := minDBCacheMB(0); g != 256 {
		t.Fatalf("got %d", g)
	}
	if g := minDBCacheMB(4096); g != 1024 {
		t.Fatalf("got %d", g)
	}
	if g := minDBCacheMB(400); g != 256 {
		t.Fatalf("got %d", g)
	}
}

func TestApplyLevelCallsHooks(t *testing.T) {
	var level, db int
	var wb int64
	hooks := Hooks{
		SetLevel:               func(l int) { level = l },
		SetDBCacheMB:           func(mb int) { db = mb },
		BaselineDBCacheMB:      4000,
		SetWriteBehindMaxBytes: func(n int64) { wb = n },
		FlushWriteBehind:       func() { t.Fatal("FlushWriteBehind must not run mid-IBD") },
	}
	var trimmed int
	hooks.TrimWorkingSet = func() { trimmed++ }
	applyLevel(hooks, LevelSoft, 2000, 4000)
	if level != 1 || db != 2000 || wb != WriteBehindSoftMax || trimmed != 1 {
		t.Fatalf("soft: level=%d db=%d wb=%d trimmed=%d", level, db, wb, trimmed)
	}
	var flushed int
	hooks.FlushWorkingSet = func() { flushed++ }
	applyLevel(hooks, LevelHard, 2000, 4000)
	if level != 2 || db != 256 || wb != WriteBehindHardMax || flushed != 1 {
		t.Fatalf("hard: level=%d db=%d wb=%d flushed=%d", level, db, wb, flushed)
	}
	applyLevel(hooks, LevelSoft, 2000, 4000)
	if flushed != 1 {
		t.Fatal("soft must not FlushWorkingSet")
	}
	if trimmed != 2 {
		t.Fatalf("soft should TrimWorkingSet each time, got %d", trimmed)
	}
	applyLevel(hooks, LevelOK, 2000, 4000)
	if level != 0 || db != 4000 || wb != WriteBehindNormal {
		t.Fatalf("ok: level=%d db=%d wb=%d", level, db, wb)
	}
}

func TestApplyLevelHoldsCacheForThePipelineBehindTheTip(t *testing.T) {
	var db int
	var wb int64
	var trimmed, flushed int
	hooks := Hooks{
		SetDBCacheMB:           func(mb int) { db = mb },
		BaselineDBCacheMB:      4000,
		SetWriteBehindMaxBytes: func(n int64) { wb = n },
		TrimWorkingSet:         func() { trimmed++ },
		FlushWorkingSet:        func() { flushed++ },
	}
	hooks.CatchUpNeeds = func() CatchUpNeeds { return CatchUpNeeds{UTXO: true, Bodies: true} }
	note := applyLevel(hooks, LevelSoft, 1000, 4000)
	if db != 4000 || trimmed != 0 || wb != WriteBehindSoftMax {
		t.Fatalf("utxo behind: db=%d trimmed=%d wb=%d", db, trimmed, wb)
	}
	if note == "" {
		t.Fatal("soft hold should explain itself")
	}
	hooks.CatchUpNeeds = func() CatchUpNeeds { return CatchUpNeeds{Bodies: true} }
	note = applyLevel(hooks, LevelSoft, 1000, 4000)
	if db != 1000 || trimmed != 1 || wb != WriteBehindNormal {
		t.Fatalf("bodies behind: db=%d trimmed=%d wb=%d", db, trimmed, wb)
	}
	if note == "" {
		t.Fatal("body hold should explain itself")
	}
	hooks.CatchUpNeeds = func() CatchUpNeeds { return CatchUpNeeds{Headers: true} }
	applyLevel(hooks, LevelSoft, 1000, 4000)
	if db != 1000 || trimmed != 2 {
		t.Fatalf("headers behind still trims a caught-up UTXO cache: db=%d trimmed=%d", db, trimmed)
	}
	hooks.CatchUpNeeds = func() CatchUpNeeds { return CatchUpNeeds{Index: true} }
	applyLevel(hooks, LevelSoft, 1000, 4000)
	if trimmed != 3 {
		t.Fatalf("index behind still trims a caught-up UTXO cache, trimmed=%d", trimmed)
	}
	applyLevel(hooks, LevelHard, 1000, 4000)
	if db != 256 || flushed != 1 {
		t.Fatalf("hard must still spill: db=%d flushed=%d", db, flushed)
	}
}
