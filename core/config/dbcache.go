// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package config

// Default / bounds for Core-style -dbcache (UTXO working-set budget in MB) and process RAM.
const (
	DefaultDBCacheMB   = 450 // Core-like conservative default when free RAM is unknown
	MinAutoDBCacheMB   = 256
	MaxAutoDBCacheMB   = 8192 // hard ceiling for explicit -dbcache (process_ram_mb clamps further)
	OSReserveDBCacheMB = 2048 // leave headroom for OS + process overhead when auto-sizing
	AutoFreeRAMPercent = 80   // use up to 80% of currently free RAM (after OS reserve)
	// AutoDBCacheOfProcessPercent caps auto dbcache as a share of process_ram_mb.
	// A large free-RAM sample at startup used to pin MaxAuto (8 GiB); the dirty
	// working set then ballooned and Windows pagefiled during the flush (observed
	// ~14 GiB private / ~1 GiB free on a 32 GiB host). Explicit dbcache stays
	// allowed up to MaxAutoDBCacheMB.
	AutoDBCacheOfProcessPercent = 16

	// DefaultProcessRAMMB is the fallback when physical RAM is unknown (and the
	// Settings placeholder). Auto sizing uses AutoProcessRAMPercent of host RAM
	// instead: a mainnet full node routinely needs far more than 2 GiB RSS.
	DefaultProcessRAMMB = 2048
	// MinProcessRAMMB / MaxProcessRAMMB bound the settings/config knob.
	MinProcessRAMMB = 1024
	MaxProcessRAMMB = 65536
	// ProcessRAMBudgetReserveMB is non-dbcache RAM we expect (write-behind, mempool, peers, Go heap).
	ProcessRAMBudgetReserveMB = 512 + 300 + 512 + 512 // ~1.8 GiB; dbcache takes what remains under the process cap
)

// AutoProcessRAMPercent is the share of physical RAM used when process_ram_mb is unset.
// Matches mempressure.CapPercent so the RAM governor and Go heap limit agree.
const AutoProcessRAMPercent = 62

// SmallHostRAMMB is the physical-RAM cutoff where AutoProcessRAMMB leaves more
// headroom for the OS. On an 8 GiB box, CapPercent (62%, ~4.7 GiB) still
// pagefiles the host and freezes RPC/wallet.
const (
	SmallHostRAMMB = 12 * 1024
	// SmallHostProcessRAMPercent caps auto process_ram on small hosts so Windows
	// and other apps keep the majority of RAM (~2.8 GiB on 8 GiB).
	SmallHostProcessRAMPercent = 35
)

// AutoProcessRAMMB sizes the process RAM ceiling from the host memory budget when
// process_ram_mb is unset. totalMB is physical RAM, or a tighter cgroup limit when
// the caller has one. totalMB <= 0 (unknown) keeps DefaultProcessRAMMB. Result is
// clamped to MinProcessRAMMB..MaxProcessRAMMB (not to DefaultProcessRAMMB: that 2 GiB
// clamp left full nodes in permanent hard pressure once RSS grew past 2 GiB).
//
// Hosts with <= 12 GiB RAM use SmallHostProcessRAMPercent instead of
// AutoProcessRAMPercent so the ceiling stays under ~3 GiB on a typical 8 GiB box.
func AutoProcessRAMMB(totalMB int64) int {
	if totalMB <= 0 {
		return DefaultProcessRAMMB
	}
	pct := AutoProcessRAMPercent
	if totalMB <= SmallHostRAMMB {
		pct = SmallHostProcessRAMPercent
	}
	n := int(totalMB * int64(pct) / 100)
	if n > MaxProcessRAMMB {
		n = MaxProcessRAMMB
	}
	if n < MinProcessRAMMB {
		n = MinProcessRAMMB
	}
	return n
}

// AutoProcessRAMMBShared splits the single-process auto ceiling across peerCount
// processes on one host (dual mainnet + testnet). peerCount below 2 returns
// AutoProcessRAMMB. An explicit process_ram_mb is not passed here.
func AutoProcessRAMMBShared(totalMB int64, peerCount int) int {
	n := AutoProcessRAMMB(totalMB)
	if peerCount < 2 {
		return n
	}
	split := n / peerCount
	// Two minimums (1024 MB each) can still oversubscribe a small host. The
	// shared floor stays runnable without giving each process the solo minimum.
	const floor = 512
	if split < floor {
		split = floor
	}
	if totalMB > 0 {
		share := int(totalMB / int64(peerCount))
		if share > 0 && split > share {
			split = share
		}
	}
	if split > MaxProcessRAMMB {
		split = MaxProcessRAMMB
	}
	if split < 256 {
		split = 256
	}
	return split
}

// EffectiveProcessRAMMBWithTotal is EffectiveProcessRAMMB with the unset case sized
// from the host memory budget (physical RAM, or a tighter cgroup limit passed in
// as totalMB). An explicit setting above that budget is lowered to the budget:
// bytes past memory.high or memory.max are not usable RAM.
func EffectiveProcessRAMMBWithTotal(configured int, totalMB int64) int {
	var n int
	if configured <= 0 {
		n = AutoProcessRAMMB(totalMB)
	} else {
		n = EffectiveProcessRAMMB(configured)
	}
	if totalMB > 0 && int64(n) > totalMB {
		n = int(totalMB)
	}
	return n
}

// EffectiveProcessRAMMB returns the process soft RAM cap in MB (0 / omitted → DefaultProcessRAMMB).
func EffectiveProcessRAMMB(configured int) int {
	if configured <= 0 {
		return DefaultProcessRAMMB
	}
	n := configured
	if n < MinProcessRAMMB {
		n = MinProcessRAMMB
	}
	if n > MaxProcessRAMMB {
		n = MaxProcessRAMMB
	}
	return n
}

// EffectiveDBCacheMB returns the UTXO/cache budget in megabytes.
// configured > 0 uses that value (capped). configured 0 / omitted = auto from free RAM when
// freeMB >= 0; otherwise DefaultDBCacheMB. Result is clamped under DefaultProcessRAMMB.
func EffectiveDBCacheMB(configured int, freeMB int64) int {
	return EffectiveDBCacheMBWithProcessRAM(configured, freeMB, DefaultProcessRAMMB)
}

// EffectiveDBCacheMBWithTotal keeps the old signature: totalMB is ignored; process_ram_mb
// (default 2 GiB) is the clamp. Prefer EffectiveDBCacheMBWithProcessRAM.
func EffectiveDBCacheMBWithTotal(configured int, freeMB, totalMB int64) int {
	_ = totalMB
	return EffectiveDBCacheMBWithProcessRAM(configured, freeMB, DefaultProcessRAMMB)
}

// EffectiveDBCacheMBWithProcessRAM resolves dbcache then clamps under processRAMMB.
func EffectiveDBCacheMBWithProcessRAM(configured int, freeMB int64, processRAMMB int) int {
	var n int
	auto := false
	if configured > 0 {
		n = configured
		if n > MaxAutoDBCacheMB {
			n = MaxAutoDBCacheMB
		}
		if n < 64 {
			n = 64
		}
	} else if freeMB < 0 {
		auto = true
		n = DefaultDBCacheMB
	} else {
		auto = true
		usable := freeMB - OSReserveDBCacheMB
		if usable < MinAutoDBCacheMB {
			if freeMB >= MinAutoDBCacheMB {
				n = MinAutoDBCacheMB
			} else {
				n = DefaultDBCacheMB
			}
		} else {
			n = int(usable * AutoFreeRAMPercent / 100)
			if n < MinAutoDBCacheMB {
				n = MinAutoDBCacheMB
			}
			if n > MaxAutoDBCacheMB {
				n = MaxAutoDBCacheMB
			}
		}
	}
	if auto {
		n = clampAutoDBCacheToProcessShare(n, processRAMMB)
	}
	return ClampDBCacheToProcessRAMMB(n, processRAMMB)
}

// clampAutoDBCacheToProcessShare keeps unset -dbcache from consuming MaxAuto on
// mid/large hosts where flush peaks still need RAM outside the coin map.
func clampAutoDBCacheToProcessShare(n, processRAMMB int) int {
	if n <= 0 {
		return n
	}
	capMB := EffectiveProcessRAMMB(processRAMMB)
	maxAuto := capMB * AutoDBCacheOfProcessPercent / 100
	if maxAuto < MinAutoDBCacheMB {
		maxAuto = MinAutoDBCacheMB
	}
	if n > maxAuto {
		return maxAuto
	}
	return n
}

// ClampDBCacheToProcessCap is retained for callers; totalMB is ignored in favour of the
// process_ram_mb budget (default 2 GiB). Prefer ClampDBCacheToProcessRAMMB.
func ClampDBCacheToProcessCap(n int, totalMB int64) int {
	_ = totalMB
	return ClampDBCacheToProcessRAMMB(n, DefaultProcessRAMMB)
}

// ClampDBCacheToProcessRAMMB lowers dbcache so budgeted pools fit under processRAMMB.
func ClampDBCacheToProcessRAMMB(n, processRAMMB int) int {
	capMB := EffectiveProcessRAMMB(processRAMMB)
	maxDB := capMB - ProcessRAMBudgetReserveMB
	if maxDB < MinAutoDBCacheMB {
		maxDB = MinAutoDBCacheMB
	}
	if n > maxDB {
		return maxDB
	}
	return n
}
