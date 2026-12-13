// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package mempressure

import "time"

const (
	// ClaimFloor is the smallest per-process ceiling we will publish when the
	// machine budget can still fit it. Below this the node cannot keep a chainstate.
	ClaimFloor int64 = 256 << 20
	// claimMinStep ignores budget noise smaller than 64 MiB so two processes
	// do not chase each other every poll.
	claimMinStep int64 = 64 << 20
	// levelRelax delays restoring caches after soft pressure clears.
	levelRelax = 30 * time.Second
)

// ProfileName classifies a host for cache and download buffer sizing.
// low: about 2 GB. balanced: up to 12 GB. high: larger machines.
func ProfileName(totalBytes int64) string {
	switch {
	case totalBytes <= 0:
		return "balanced"
	case totalBytes < 3<<30:
		return "low"
	case totalBytes <= 12<<30:
		return "balanced"
	default:
		return "high"
	}
}

// tableBudgetBytes is the combined DogeGo target for a host size.
// These are starting points. CombinedBudgetBytes clamps them to what the
// machine can actually spare.
func tableBudgetBytes(totalBytes int64) int64 {
	switch {
	case totalBytes <= 0:
		return 0
	case totalBytes < 3<<30:
		return 1100 << 20 // 1.1 GiB on a 2 GB class machine
	case totalBytes < 6<<30:
		return 2400 << 20 // 2.4 GiB on a 4 GB class machine
	case totalBytes <= 12<<30:
		return 5 << 30 // 5 GiB on an 8 GB class machine
	case totalBytes <= 24<<30:
		return 10752 << 20 // 10.5 GiB on a 16 GB class machine
	default:
		return 22 << 30 // 22 GiB on a 32 GB class machine
	}
}

// AvailableForBudget adds DogeGo's own RSS back onto the OS available figure.
// Available memory does not include the bytes this process already holds, so
// using it raw sets the cap under the working set and the governor trims forever.
func AvailableForBudget(available, dogegoRSS int64) int64 {
	if available < 0 {
		return -1
	}
	if dogegoRSS < 0 {
		dogegoRSS = 0
	}
	sum := available + dogegoRSS
	if sum < available {
		return available
	}
	return sum
}

// FixedBytes is the memory this process cannot give back by spilling caches.
// reclaimable is what hard pressure can spill (coin working set, queued block
// bodies). collectible is heap the collector can already free.
//
// Two views, the larger wins. RSS covers memory outside the Go heap (GPU
// buffers, runtime). The live heap covers a host that has paged part of the
// process out, where RSS understates what the node needs.
func FixedBytes(rss, liveHeap, reclaimable, collectible int64) int64 {
	if reclaimable < 0 {
		reclaimable = 0
	}
	if collectible < 0 {
		collectible = 0
	}
	byRSS := rss - reclaimable - collectible
	byHeap := liveHeap - reclaimable
	fixed := byRSS
	if byHeap > fixed {
		fixed = byHeap
	}
	if fixed < 0 {
		fixed = 0
	}
	return fixed
}

// FloorClaim is the lowest ceiling a process can work under: its fixed memory
// plus room to work in (a quarter of it, never less than ClaimFloor).
//
// A ceiling under the fixed part cannot be met. Live on an 8 GiB dual node: a
// 0.85 GiB ceiling against 1.3 GiB of live heap with about 5000 cached coins.
// The governor stayed at hard for four hours, the collector took 33% to 56% of
// the CPU, and resident memory never fell, because nothing was left to spill.
func FloorClaim(fixed int64) int64 {
	if fixed < 0 {
		fixed = 0
	}
	room := fixed / 4
	if room < ClaimFloor {
		room = ClaimFloor
	}
	return fixed + room
}

// CombinedBudgetBytes is the RAM all DogeGo processes on this machine may share.
// availableBytes < 0 means available RAM is unknown.
//
// Hosts at or under 12 GiB keep the proven 35% ceiling. The table's 5 GiB target
// on an 8 GiB machine is what previously pushed the host into the page file.
func CombinedBudgetBytes(totalBytes, availableBytes int64) int64 {
	if totalBytes <= 0 && availableBytes <= 0 {
		return 0
	}
	target := tableBudgetBytes(totalBytes)
	if target <= 0 && availableBytes > 0 {
		target = availableBytes / 2
	}
	if totalBytes > 0 && totalBytes <= 12<<30 {
		safe := totalBytes * 35 / 100
		if safe > 0 && (target <= 0 || target > safe) {
			target = safe
		}
	}
	if availableBytes > 0 {
		room := availableBytes - 512<<20
		if room < 256<<20 {
			room = 256 << 20
		}
		if target > room {
			target = room
		}
	}
	if totalBytes > 0 {
		if cap := totalBytes * 70 / 100; cap > 0 && target > cap {
			target = cap
		}
	}
	if target < 256<<20 && totalBytes >= 512<<20 {
		target = 256 << 20
	}
	return target
}

// DesiredClaim is this process's share of the machine budget.
// otherClaims is the sum of ceilings already published by live peers.
// peerCount includes this process. configured <= 0 means no operator override.
//
// When no peer has published a claim yet, each process takes a fair share so
// two processes cannot both grab the whole budget in the same second.
// A peer that is under its share leaves the remainder free to borrow.
func DesiredClaim(budget, configured, otherClaims int64, peerCount int) int64 {
	if peerCount < 1 {
		peerCount = 1
	}
	if budget <= 0 {
		if configured > 0 {
			return configured
		}
		return ClaimFloor
	}
	remain := budget - otherClaims
	if remain < 0 {
		remain = 0
	}
	want := remain
	if otherClaims == 0 && peerCount > 1 {
		fair := budget / int64(peerCount)
		if fair > 0 && want > fair {
			want = fair
		}
	}
	if configured > 0 && configured < want {
		want = configured
	}
	if want < ClaimFloor && otherClaims+ClaimFloor <= budget {
		want = ClaimFloor
	}
	if want < 64<<20 && budget >= 64<<20 && otherClaims+64<<20 <= budget {
		want = 64 << 20
	}
	return want
}

// StepClaim moves the published ceiling part of the way toward desired.
// The first claim (current <= 0) is applied immediately. Later changes smaller
// than 64 MiB are ignored, and larger ones move 25% per call.
func StepClaim(current, desired int64) int64 {
	if current <= 0 || desired <= 0 {
		if desired > 0 {
			return desired
		}
		return current
	}
	delta := desired - current
	if delta < 0 {
		delta = -delta
	}
	if delta < claimMinStep {
		return current
	}
	step := (desired - current) / 4
	if step == 0 {
		if desired > current {
			step = 1
		} else {
			step = -1
		}
	}
	return current + step
}

// holdSoft keeps soft trimming for levelRelax after pressure clears so the
// cache size does not jump back and forth every poll. Hard pressure is never delayed.
func holdSoft(prev, next Level, relaxAt, now time.Time) (Level, time.Time) {
	if prev == LevelSoft && next == LevelOK {
		if relaxAt.IsZero() {
			relaxAt = now
		}
		if now.Sub(relaxAt) < levelRelax {
			return LevelSoft, relaxAt
		}
	}
	return next, time.Time{}
}

// writeBehindCeiling is the IBD ingest buffer for a profile when RAM is fine.
func writeBehindCeiling(profile string) int64 {
	switch profile {
	case "low":
		return WriteBehindSoftMax
	case "balanced":
		return 256 << 20
	default:
		return WriteBehindNormal
	}
}
