// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package config

import "testing"

func TestEffectiveDBCacheMB(t *testing.T) {
	// 2000 MB dbcache does not fit under the 2 GiB process cap once reserves are subtracted.
	wantExplicit := ClampDBCacheToProcessRAMMB(2000, DefaultProcessRAMMB)
	if g := EffectiveDBCacheMB(2000, 8000); g != wantExplicit {
		t.Fatalf("explicit: got %d want %d", g, wantExplicit)
	}
	wantUnknown := ClampDBCacheToProcessRAMMB(DefaultDBCacheMB, DefaultProcessRAMMB)
	if g := EffectiveDBCacheMB(0, -1); g != wantUnknown {
		t.Fatalf("unknown free: got %d want %d", g, wantUnknown)
	}
	// Auto from free RAM is clamped under DefaultProcessRAMMB (2 GiB) − reserves.
	if g := EffectiveDBCacheMB(0, 16384); g < MinAutoDBCacheMB || g > DefaultProcessRAMMB {
		t.Fatalf("auto large: got %d", g)
	}
	if g := EffectiveDBCacheMB(0, 500); g < MinAutoDBCacheMB && g != DefaultDBCacheMB {
		t.Fatalf("tight free: got %d", g)
	}
	if g := EffectiveDBCacheMB(99999, 1000); g != ClampDBCacheToProcessRAMMB(MaxAutoDBCacheMB, DefaultProcessRAMMB) {
		t.Fatalf("cap: got %d", g)
	}
}

func TestAutoDBCacheDoesNotPinMaxOnLargeHost(t *testing.T) {
	// 32 GiB host, plenty of free RAM at startup: old auto pinned MaxAuto (8 GiB)
	// and later thrased during a huge dirty flush.
	const totalMB = 32 * 1024
	ram := AutoProcessRAMMB(totalMB)
	got := EffectiveDBCacheMBWithProcessRAM(0, 28*1024, ram)
	maxShare := ram * AutoDBCacheOfProcessPercent / 100
	if got > maxShare {
		t.Fatalf("auto dbcache %d exceeds %d%% of process_ram %d (max %d)", got, AutoDBCacheOfProcessPercent, ram, maxShare)
	}
	if got > 4096 {
		t.Fatalf("auto dbcache %d still too large for a 32 GiB desktop IBD", got)
	}
	if got < MinAutoDBCacheMB {
		t.Fatalf("auto dbcache %d below minimum", got)
	}
	// Explicit 8192 remains allowed (then clamped only by process room).
	explicit := EffectiveDBCacheMBWithProcessRAM(8192, 28*1024, ram)
	if explicit != ClampDBCacheToProcessRAMMB(8192, ram) {
		t.Fatalf("explicit: got %d want %d", explicit, ClampDBCacheToProcessRAMMB(8192, ram))
	}
}

func TestAutoProcessRAMMBShared(t *testing.T) {
	const total = 8 * 1024
	solo := AutoProcessRAMMB(total)
	shared := AutoProcessRAMMBShared(total, 2)
	if shared >= solo {
		t.Fatalf("dual cap %d should be under solo %d", shared, solo)
	}
	if shared*2 > solo+1 && shared > 512 {
		// Split of the solo ceiling, unless the floor raised it.
		t.Fatalf("two processes %d exceed the solo ceiling %d", shared*2, solo)
	}
	if AutoProcessRAMMBShared(total, 1) != solo {
		t.Fatal("one peer keeps the solo ceiling")
	}
	if AutoProcessRAMMBShared(0, 2) != DefaultProcessRAMMB/2 && AutoProcessRAMMBShared(0, 2) < 256 {
		t.Fatalf("unknown RAM split: %d", AutoProcessRAMMBShared(0, 2))
	}
}

func TestClampDBCacheToProcessRAMMB(t *testing.T) {
	if g := ClampDBCacheToProcessRAMMB(30000, DefaultProcessRAMMB); g >= DefaultProcessRAMMB || g < MinAutoDBCacheMB {
		t.Fatalf("clamp large: got %d", g)
	}
	// Core's 450 MB dbcache is above the room left under a 2 GiB process cap.
	if g := ClampDBCacheToProcessRAMMB(450, DefaultProcessRAMMB); g != MinAutoDBCacheMB {
		t.Fatalf("default cap clamps 450: got %d want %d", g, MinAutoDBCacheMB)
	}
	if g := ClampDBCacheToProcessRAMMB(450, 8192); g != 450 {
		t.Fatalf("explicit larger process keeps 450: got %d", g)
	}
	if g := EffectiveDBCacheMBWithProcessRAM(0, 28000, DefaultProcessRAMMB); g > DefaultProcessRAMMB {
		t.Fatalf("auto still over process cap: got %d", g)
	}
}

func TestAutoProcessRAMMBUsesHostFraction(t *testing.T) {
	if g := AutoProcessRAMMB(0); g != DefaultProcessRAMMB {
		t.Fatalf("unknown: got %d", g)
	}
	if g := AutoProcessRAMMB(-1); g != DefaultProcessRAMMB {
		t.Fatalf("negative: got %d", g)
	}
	want32 := int(32 * 1024 * AutoProcessRAMPercent / 100)
	if g := AutoProcessRAMMB(32 * 1024); g != want32 {
		t.Fatalf("large host: got %d want %d", g, want32)
	}
	if DefaultProcessRAMMB != 2048 {
		t.Fatalf("process default placeholder: got %d want 2048", DefaultProcessRAMMB)
	}
	if g := AutoProcessRAMMB(1500); g != MinProcessRAMMB {
		t.Fatalf("small host: got %d want %d", g, MinProcessRAMMB)
	}
	// 8 GiB machine: SmallHostProcessRAMPercent (~2.8 GiB), not CapPercent (62%),
	// which pagefiled the host and froze RPC.
	const eightGB int64 = 8 * 1024
	got8 := AutoProcessRAMMB(eightGB)
	want8 := int(eightGB * int64(SmallHostProcessRAMPercent) / 100)
	if got8 != want8 {
		t.Fatalf("8 GiB auto: got %d want %d", got8, want8)
	}
	if got8 >= int(eightGB)*AutoProcessRAMPercent/100 {
		t.Fatalf("8 GiB auto %d must be under plain CapPercent sizing", got8)
	}
}

func TestCgroupBudgetLowersAutoRAMAndDBCache(t *testing.T) {
	// 16 GiB board with systemd MemoryHigh=6G. Auto sizing uses 6 GiB, not 16.
	const highMB int64 = 6 * 1024
	ram := EffectiveProcessRAMMBWithTotal(0, highMB)
	want := AutoProcessRAMMB(highMB) // includes small-host OS reserve
	if ram != want {
		t.Fatalf("auto ram: got %d want %d", ram, want)
	}
	if int64(ram) >= highMB {
		t.Fatalf("auto ram %d is not under the cgroup budget %d", ram, highMB)
	}
	// Same board with no cgroup still uses physical RAM.
	phys := EffectiveProcessRAMMBWithTotal(0, 16*1024)
	if phys <= ram {
		t.Fatalf("physical auto %d should exceed cgroup auto %d", phys, ram)
	}
	if g := EffectiveProcessRAMMBWithTotal(8192, highMB); g != int(highMB) {
		t.Fatalf("explicit over cgroup: got %d want %d", g, highMB)
	}
	if g := EffectiveProcessRAMMBWithTotal(2048, highMB); g != 2048 {
		t.Fatalf("explicit under cgroup: got %d", g)
	}
	// Host free looks large; dbcache still has to fit under the cgroup-sized process cap.
	db := EffectiveDBCacheMBWithProcessRAM(0, 14*1024, ram)
	room := ram - ProcessRAMBudgetReserveMB
	if db <= 0 || db > room || int64(db) >= highMB {
		t.Fatalf("dbcache %d does not fit under cgroup %d (process %d, room %d)", db, highMB, ram, room)
	}
}

func TestEffectiveProcessRAMMB(t *testing.T) {
	if g := EffectiveProcessRAMMB(0); g != DefaultProcessRAMMB {
		t.Fatalf("default: got %d", g)
	}
	if g := EffectiveProcessRAMMB(8192); g != 8192 {
		t.Fatalf("explicit: got %d", g)
	}
	if g := EffectiveProcessRAMMB(100); g != MinProcessRAMMB {
		t.Fatalf("min clamp: got %d", g)
	}
}
