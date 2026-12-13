// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"sort"
	"time"

	"dogego/applog"
)

// laneDeliverySample tracks recent block deliveries for adaptive per-peer in-flight budgets.
type laneDeliverySample struct {
	at time.Time
	n  int
}

// ibdBudgetSteps is the asymmetric climb ladder (Core starts at 16; fat only when earned).
var ibdBudgetSteps = []int{
	ibdPeerInFlightSlowFloor,
	ibdPeerInFlightSlow,
	ibdPeerInFlightInitial,
	32,
	ibdPeerInFlightFast,
	128,
	ibdPeerInFlightMax,
}

// noteLaneBlocksDeliveredLocked records n bodies received on lane for EWMA budgeting.
// Caller must hold s.mu.
func (s *progressiveRawState) noteLaneBlocksDeliveredLocked(lane, n int) {
	if s == nil || lane < 0 || n <= 0 {
		return
	}
	if s.laneDelivery == nil {
		s.laneDelivery = make(map[int][]laneDeliverySample)
	}
	now := time.Now()
	s.laneDelivery[lane] = append(s.laneDelivery[lane], laneDeliverySample{at: now, n: n})
	s.trimLaneDeliveryLocked(lane, now)
}

func (s *progressiveRawState) trimLaneDeliveryLocked(lane int, now time.Time) {
	samples := s.laneDelivery[lane]
	if len(samples) == 0 {
		return
	}
	cut := 0
	for cut < len(samples) && now.Sub(samples[cut].at) > ibdPeerDeliveryWindow {
		cut++
	}
	if cut > 0 {
		s.laneDelivery[lane] = append([]laneDeliverySample(nil), samples[cut:]...)
	}
}

// effectiveLaneDownloadTimeoutLocked returns the in-flight window for one lane.
// During body IBD the base cap is 30s; lanes with recent deliveries may use up to 90s
// (still below Core's multi-minute window so disconnects do not freeze claims for long).
func (s *progressiveRawState) effectiveLaneDownloadTimeoutLocked(bs *BlockStoreCtx, lanes, lane int) time.Duration {
	base := EffectiveBlockDownloadTimeout(bs, lanes)
	if base != bodyIBDBlockDownloadTimeout {
		return base
	}
	if s != nil && s.laneDeliveryRateLocked(lane) > 0 {
		others := lanes - 1
		if others < 0 {
			others = 0
		}
		core := BlockDownloadTimeout(others, 60)
		if core > bodyIBDProgressDownloadTimeout {
			return bodyIBDProgressDownloadTimeout
		}
		return core
	}
	return bodyIBDBlockDownloadTimeout
}

// laneDeliveryRateLocked returns blocks/sec delivered on lane over ibdPeerDeliveryWindow.
func (s *progressiveRawState) laneDeliveryRateLocked(lane int) float64 {
	if s == nil || s.laneDelivery == nil {
		return 0
	}
	now := time.Now()
	s.trimLaneDeliveryLocked(lane, now)
	samples := s.laneDelivery[lane]
	if len(samples) == 0 {
		return 0
	}
	total := 0
	for _, sm := range samples {
		total += sm.n
	}
	elapsed := now.Sub(samples[0].at)
	if elapsed < time.Second {
		elapsed = time.Second
	}
	return float64(total) / elapsed.Seconds()
}

func ibdBudgetStepIndex(budget int) int {
	best := 0
	for i, step := range ibdBudgetSteps {
		if budget >= step {
			best = i
		}
	}
	return best
}

func ibdBudgetStepUp(budget int) int {
	i := ibdBudgetStepIndex(budget)
	if i+1 < len(ibdBudgetSteps) {
		return ibdBudgetSteps[i+1]
	}
	return ibdBudgetSteps[len(ibdBudgetSteps)-1]
}

func ibdBudgetStepDown(budget int) int {
	i := ibdBudgetStepIndex(budget)
	if i > 0 {
		return ibdBudgetSteps[i-1]
	}
	return ibdBudgetSteps[0]
}

// targetBudgetFromRate maps delivery rate to a desired in-flight budget.
// Rate alone never floors below Core's 16 - that death spiral (trim→slow rate→budget 4)
// was observed live: dozens of "trimmed … to budget 4" with contiguous stuck.
// Only hard stall / download-timeout paths may apply SlowFloor / Slow.
// During deep IBD with small/mid Dogecoin bodies, start above 16 so multi-peer pipes
// stay full (live: 25 lanes × ~10 in flight ≈ Core with one peer; scraps kept rates
// too low to ever climb the adaptive ladder).
func targetBudgetFromRate(rate float64, samples int) int {
	if samples == 0 || rate <= 0 {
		return ibdPeerInFlightInitial
	}
	switch {
	case rate < 2:
		return ibdPeerInFlightInitial
	case rate < 4:
		return 32
	case rate < 8:
		return ibdPeerInFlightFast
	case rate < 12:
		return 128
	case rate < 20:
		return 128
	default:
		return ibdPeerInFlightMax
	}
}

// ibdDeepBodyStartBudget is the body-IBD per-peer budget (MemeBlocks peerInFlightMax = 256).
func ibdDeepBodyStartBudget(bs *BlockStoreCtx) int {
	if bs == nil || !(shouldAggressiveBodyFetch(bs) || ShouldDeferConnectForBodyDownload(bs) || ShouldPauseHeaderCatchUpForBodyIBD(bs, 0)) {
		return ibdPeerInFlightInitial
	}
	return ibdPeerInFlightMax
}

// estimateBodyBytesForHeight approximates Dogecoin body size for byte-in-flight caps.
func estimateBodyBytesForHeight(height int64) int64 {
	switch {
	case height < 100_000:
		return 500
	case height < 500_000:
		return 2_000
	case height < 1_000_000:
		return 10_000
	case height < 3_000_000:
		return 30_000
	default:
		return 60_000
	}
}

func capBudgetByBytes(budget int, heightHint int64) int {
	if budget < 1 {
		return budget
	}
	est := estimateBodyBytesForHeight(heightHint)
	if est < 1 {
		return budget
	}
	maxByBytes := int(ibdPeerByteCap / est)
	if maxByBytes < ibdPeerInFlightInitial {
		maxByBytes = ibdPeerInFlightInitial
	}
	if budget > maxByBytes {
		return maxByBytes
	}
	return budget
}

// peerInFlightBudget returns how many heights this sync lane may hold in flight.
// Unknown peers start at 16; hard-stall/timeout peers drop briefly; fast peers climb
// one budget step at a time so soft-stalls cannot permanently collapse throughput.
func (s *progressiveRawState) peerInFlightBudget(bs *BlockStoreCtx, lane int) int {
	base := EffectiveProgressiveBatchSizeForIBD(bs, s.syncWorkerCount())
	if s == nil {
		return base
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peerInFlightBudgetLocked(bs, lane)
}

func (s *progressiveRawState) peerInFlightBudgetLocked(bs *BlockStoreCtx, lane int) int {
	base := EffectiveProgressiveBatchSizeForIBD(bs, s.syncWorkers)
	if base < 1 {
		base = ibdPeerInFlightInitial
	}
	bodyIBD := shouldAggressiveBodyFetch(bs) || (bs != nil && (ShouldDeferConnectForBodyDownload(bs) || ShouldPauseHeaderCatchUpForBodyIBD(bs, 0)))
	nearTip := !bodyIBD
	if nearTip {
		return base
	}
	now := time.Now()
	// Soft/hard RAM pressure: shrink the getdata pipe before Windows OOM.
	// Soft uses the "fast" floor (64); hard stays there for body IBD (do not collapse to 8).
	if s.ramPressureLevel >= 1 {
		floor := ibdPeerInFlightFast
		if !bodyIBD {
			floor = ibdPeerInFlightSlow
		}
		s.setLaneBudgetAppliedLocked(lane, floor)
		return floor
	}
	// Hard stall / download-timeout floors the budget briefly (MemeBlocks drops the peer).
	if s.lastStallPeer != "" && s.laneAddr != nil {
		if addr := s.laneAddr[lane]; addr != "" && addr == s.lastStallPeer {
			if !s.lastStallAt.IsZero() && now.Sub(s.lastStallAt) < 2*ibdPeerDeliveryWindow {
				s.setLaneBudgetAppliedLocked(lane, ibdPeerInFlightSlowFloor)
				return ibdPeerInFlightSlowFloor
			}
		}
	}
	if s.lastDownloadTimeoutPeer != "" && s.laneAddr != nil {
		if addr := s.laneAddr[lane]; addr != "" && addr == s.lastDownloadTimeoutPeer {
			if !s.lastDownloadTimeoutAt.IsZero() && now.Sub(s.lastDownloadTimeoutAt) < 2*ibdPeerDeliveryWindow {
				s.setLaneBudgetAppliedLocked(lane, ibdPeerInFlightSlow)
				return ibdPeerInFlightSlow
			}
		}
	}

	// Body IBD at OK pressure: MemeBlocks flat 256 per peer. Soft/hard handled above.
	applied := ibdPeerInFlightMax
	s.setLaneBudgetAppliedLocked(lane, applied)
	return applied
}

func (s *progressiveRawState) setLaneBudgetAppliedLocked(lane, budget int) {
	if s.laneBudgetApplied == nil {
		s.laneBudgetApplied = make(map[int]int)
	}
	s.laneBudgetApplied[lane] = budget
}

// trimLaneInFlightToBudgetLocked releases excess ahead claims when a lane's budget drops.
// Keeps the lowest heights (including the hole if owned). Returns freed count.
// Caller must hold s.mu.
func (s *progressiveRawState) trimLaneInFlightToBudgetLocked(lane, budget int) int {
	if s == nil || lane < 0 || budget < 0 || s.inFlightLane == nil {
		return 0
	}
	var heights []int64
	for h, l := range s.inFlightLane {
		if l == lane {
			heights = append(heights, h)
		}
	}
	if len(heights) <= budget {
		return 0
	}
	// Drop the highest (ahead) heights first so a contiguous-hole claim is kept.
	sort.Slice(heights, func(i, j int) bool { return heights[i] < heights[j] })
	freed := 0
	for i := budget; i < len(heights); i++ {
		h := heights[i]
		s.clearInFlightHeightLocked(h)
		freed++
	}
	if freed > 0 {
		s.idleFull = false
	}
	return freed
}

// shedExcessLaneInFlight releases this lane's claims above its live budget.
// Body IBD stays at 256 per peer. Soft/hard RAM pressure already lowers that
// budget to 64; this only drops heights past the number new getdata is allowed to add.
// Returns the budget the caller should treat as full.
func (s *progressiveRawState) shedExcessLaneInFlight(bs *BlockStoreCtx, lane int) int {
	if s == nil || lane < 0 {
		return 0
	}
	budget := s.peerInFlightBudget(bs, lane)
	if budget < 1 {
		budget = progressiveBatchSize
	}
	if s.laneInFlightCount(lane) <= budget {
		return budget
	}
	s.mu.Lock()
	trimmed := s.trimLaneInFlightToBudgetLocked(lane, budget)
	s.mu.Unlock()
	if trimmed > 0 {
		applog.Line("block", fmt.Sprintf("trimmed %d excess in-flight height(s) on lane %d to budget %d", trimmed, lane, budget))
	}
	return budget
}

// laneBudgetSnapshotLocked builds peer→budget for RPC/UI without mutating ramp state.
// Caller must hold s.mu.
func (s *progressiveRawState) laneBudgetSnapshotLocked(bs *BlockStoreCtx) map[string]int {
	out := make(map[string]int)
	if s == nil || s.laneAddr == nil {
		return out
	}
	now := time.Now()
	for lane, addr := range s.laneAddr {
		if addr == "" {
			continue
		}
		budget := ibdPeerInFlightInitial
		if bs != nil {
			budget = ibdDeepBodyStartBudget(bs)
		} else if s.lastTip > 100_000 || s.blocksStoredIBD > 10_000 {
			// snapshot() often has no BlockStoreCtx; still show the deep-IBD floor.
			budget = ibdPeerInFlightFast
		}
		if s.laneBudgetApplied != nil {
			if prev, ok := s.laneBudgetApplied[lane]; ok && prev > 0 {
				budget = prev
			}
		}
		// Reflect active hard floors without stepping the asymmetric ramp.
		if s.lastStallPeer != "" && addr == s.lastStallPeer &&
			!s.lastStallAt.IsZero() && now.Sub(s.lastStallAt) < 2*ibdPeerDeliveryWindow {
			budget = ibdPeerInFlightSlowFloor
		} else if s.lastDownloadTimeoutPeer != "" && addr == s.lastDownloadTimeoutPeer &&
			!s.lastDownloadTimeoutAt.IsZero() && now.Sub(s.lastDownloadTimeoutAt) < 2*ibdPeerDeliveryWindow {
			budget = ibdPeerInFlightSlow
		} else {
			floor := ibdPeerInFlightInitial
			if bs != nil {
				floor = ibdDeepBodyStartBudget(bs)
			} else if s.lastTip > 100_000 || s.blocksStoredIBD > 10_000 {
				floor = ibdPeerInFlightFast
			}
			if budget < floor {
				budget = floor
			}
		}
		out[addr] = budget
	}
	return out
}
