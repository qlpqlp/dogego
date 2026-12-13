// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"dogego/applog"
)

// ibdThroughputBoostInterval throttles boost actions so we do not churn peers every tick.
const ibdThroughputBoostInterval = 15 * time.Second

// ibdThroughputGovernorTick is the background poll while bodies lag headers.
// btcd's blockHandler checks the download window continuously. 15s left the
// hole unclaimed after a stalled read returned.
const ibdThroughputGovernorTick = 2 * time.Second

// ibdShortContigRateWindow reacts to recent hole-fill stalls (10m rolling avg hides burst-then-freeze).
const ibdShortContigRateWindow = 90 * time.Second

// ibdHoleBoostStallAfter releases the contiguous hole faster while throughput is below target.
const ibdHoleBoostStallAfter = 12 * time.Second

// ibdThroughputBoostDuration keeps aggressive levers active briefly after each recovery pass.
const ibdThroughputBoostDuration = 45 * time.Second

// ibdThroughputBoostCooldown prevents re-arming soft-stall / ahead-trim every tick when the
// long-run rate is merely below target (that used to keep boost permanently armed mid-chain).
const ibdThroughputBoostCooldown = 3 * time.Minute

// ibdBoostMaxFrontierClaimPeers races more peers on the hole during low-throughput recovery.
const ibdBoostMaxFrontierClaimPeers = 48

// ibdBoostMaxAheadInFlight caps ahead heights past the hole per lane during boost trims.
const ibdBoostMaxAheadInFlight = 64

// ibdBoostGlobalAheadCap triggers lane trims when total ahead in-flight exceeds this during boost.
const ibdBoostGlobalAheadCap = 384

// ibdThroughputTargetBPMForHeight returns a stored/min floor for Dogecoin body sizes.
// Targets stay ambitious so boost keeps racing tip+1; hole-first claiming (not a low target)
// is what prevents ahead-fill from collapsing contiguous tip advance mid-chain.
func ibdThroughputTargetBPMForHeight(h int64) float64 {
	switch {
	case h < 100_000:
		return 8000
	case h < 500_000:
		return 7000
	case h < 1_000_000:
		return 6000
	case h < 2_500_000:
		return 5500
	case h < 3_500_000:
		return 5000
	default:
		return 4000
	}
}

func (s *progressiveRawState) throughputTargetBPMLocked(bs *BlockStoreCtx) float64 {
	h := int64(0)
	if bs != nil {
		h = bs.ContiguousRawHeight()
		if h < 0 {
			h = 0
		}
	}
	return ibdThroughputTargetBPMForHeight(h)
}

// IBDThroughputGovernorParams wires the background stored/min governor (assist-only path included).
type IBDThroughputGovernorParams struct {
	Ctx              context.Context
	BlockStore       *BlockStoreCtx
	Raw              *progressiveRawState
	PeerMgr          *PeerMgr
	Assist           **BlockAssistCandidates
	Feed             *PeerDiscoveryFeed
	Discovered       *[]string
	Scorer           *BlockPeerScorer
	Added            func() []string
	Launch           func() BlockAssistLaunchParams
	RefreshDiscovery func() []string
	EnsureAssist     func()
	PrimaryMW        func() *MsgWriter
}

// StartIBDThroughputGovernor runs boost/recovery on a timer independent of primary P2P read stalls.
func StartIBDThroughputGovernor(p IBDThroughputGovernorParams) {
	if p.Ctx == nil || p.BlockStore == nil || p.Raw == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(ibdThroughputGovernorTick)
		defer ticker.Stop()
		var lastBoost time.Time
		var lastRecover time.Time
		var lastAssistRefresh time.Time
		var quietOn bool
		for {
			select {
			case <-p.Ctx.Done():
				if quietOn {
					applog.SetQuietHotPath(false)
				}
				return
			case <-ticker.C:
				behind := BodiesBehindHeaders(p.BlockStore)
				if behind != quietOn {
					quietOn = behind
					applog.SetQuietHotPath(behind)
					if behind {
						applog.Line("ibd", "quiet hot-path logging on (suppress netmsg/index Trace during body IBD)")
					} else {
						applog.Line("ibd", "quiet hot-path logging off (stored bodies caught local header tip)")
					}
				}
				if !p.Raw.bodiesDownloadActive(p.BlockStore) {
					continue
				}
				assist := peerAssistPool(p.Assist)
				discovered := peerDiscoveredAddrs(p.Discovered)
				added := []string(nil)
				if p.Added != nil {
					added = p.Added()
				}
				var mw *MsgWriter
				if p.PrimaryMW != nil {
					mw = p.PrimaryMW()
				}
				MaybeBoostIBDThroughput(mw, p.PeerMgr, p.Raw, p.BlockStore, assist, p.Feed, discovered, p.Scorer, added, &lastBoost, &lastAssistRefresh, p.Launch, p.RefreshDiscovery)
				MaybeRecoverIBDStall(mw, p.PeerMgr, p.Raw, p.BlockStore, assist, p.Feed, discovered, p.Scorer, added, &lastRecover, p.Launch, p.RefreshDiscovery, p.EnsureAssist)
			}
		}
	}()
}

func peerAssistPool(p **BlockAssistCandidates) *BlockAssistCandidates {
	if p == nil || *p == nil {
		return nil
	}
	return *p
}

func peerDiscoveredAddrs(p *[]string) []string {
	if p == nil || *p == nil {
		return nil
	}
	return *p
}

// recentShortContiguousBlocksPerMinuteLocked is contiguous blk/min over ~90s. Caller holds s.mu.
func (s *progressiveRawState) recentShortContiguousBlocksPerMinuteLocked() float64 {
	if s == nil || len(s.contigRateSamples) < 2 {
		return 0
	}
	now := time.Now()
	first := s.contigRateSamples[0]
	last := s.contigRateSamples[len(s.contigRateSamples)-1]
	cutoff := now.Add(-ibdShortContigRateWindow)
	// Tip frozen longer than the short window: do not report a pre-stall average as "healthy".
	// That permanently skipped hole-race arming while assists only scraped ahead remnants.
	if last.at.Before(cutoff) {
		return 0
	}
	for i := range s.contigRateSamples {
		if !s.contigRateSamples[i].at.Before(cutoff) {
			first = s.contigRateSamples[i]
			break
		}
	}
	elapsed := last.at.Sub(first.at)
	if elapsed < ibdRateMinWindow {
		return 0
	}
	delta := last.cum - first.cum
	if delta <= 0 {
		return 0
	}
	return float64(delta) / elapsed.Minutes()
}

func (s *progressiveRawState) throughputBoostActiveLocked(bs *BlockStoreCtx) bool {
	if s == nil {
		return false
	}
	// Aggressive levers (12s soft-stall, 8-way hole race, ahead trims) apply only during the
	// finite boost window. Seeking below target must NOT keep them permanently armed.
	_ = bs
	return !s.throughputBoostUntil.IsZero() && time.Now().Before(s.throughputBoostUntil)
}

// shouldArmThroughputBoostLeversLocked is true when short-term rate is critically low or the
// contiguous hole is stuck - not merely when long-run rate is a bit under the height target.
func (s *progressiveRawState) shouldArmThroughputBoostLeversLocked(bs *BlockStoreCtx) bool {
	if !s.shouldSeekThroughputBoostLocked(bs) {
		return false
	}
	// Contiguous tip frozen: always arm hole-race (mid-band stale shortBPM used to skip this).
	const contigFreezeArmAfter = 15 * time.Second
	if n := len(s.contigRateSamples); n > 0 {
		if time.Since(s.contigRateSamples[n-1].at) >= contigFreezeArmAfter {
			return true
		}
	}
	if !s.stallingSince.IsZero() && time.Since(s.stallingSince) >= 8*time.Second {
		return true
	}
	target := s.throughputTargetBPMLocked(bs)
	short := s.recentShortContiguousBlocksPerMinuteLocked()
	if short > 0 && short < target*0.5 {
		return true
	}
	if short > 0 {
		return false
	}
	frontier := bs.ContiguousRawHeight() + 1
	if frontier < 1 {
		frontier = 1
	}
	var ahead int64
	for h := range s.inFlight {
		if h > frontier {
			ahead++
		}
	}
	return ahead >= ibdBoostGlobalAheadCap
}

// throughputBoostActive reports whether low-throughput recovery levers should apply.
func (s *progressiveRawState) throughputBoostActive(bs *BlockStoreCtx) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.throughputBoostActiveLocked(bs)
}

func (s *progressiveRawState) shouldSeekThroughputBoostLocked(bs *BlockStoreCtx) bool {
	if bs == nil || !BodiesBehindHeaders(bs) {
		return false
	}
	if bs.Journal == nil {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	cont := bs.ContiguousRawHeight()
	if cont < 0 {
		cont = 0
	}
	if tip-cont <= forwardIBDParallelWindow {
		return false
	}
	// Contiguous tip not advancing: always seek (stale shortBPM used to hide this).
	const contigFreezeSeekAfter = 15 * time.Second
	if n := len(s.contigRateSamples); n > 0 {
		if time.Since(s.contigRateSamples[n-1].at) >= contigFreezeSeekAfter {
			return true
		}
	}
	target := s.throughputTargetBPMLocked(bs)
	short := s.recentShortContiguousBlocksPerMinuteLocked()
	if short >= target {
		return false
	}
	if short > 0 {
		return true
	}
	frontier := cont + 1
	if _, blocked := s.inFlight[frontier]; blocked && !s.stallingSince.IsZero() {
		if time.Since(s.stallingSince) >= 8*time.Second {
			return true
		}
	}
	long := s.recentContiguousBlocksPerMinuteLocked()
	if long > 0 && long < target {
		return true
	}
	// Large ahead pipeline with a blocked hole - stored/min will collapse even if the
	// rolling average has not caught up yet.
	var ahead int64
	for h := range s.inFlight {
		if h > frontier {
			ahead++
		}
	}
	return ahead >= ibdBoostGlobalAheadCap
}

func (s *progressiveRawState) maxFrontierClaimPeersLocked(bs *BlockStoreCtx) int {
	if s.throughputBoostActiveLocked(bs) {
		return ibdBoostMaxFrontierClaimPeers
	}
	return maxFrontierClaimPeers
}

// trimLaneAheadOfFrontierLocked drops far-ahead claims on one lane so bandwidth serves the hole.
func (s *progressiveRawState) trimLaneAheadOfFrontierLocked(lane int, frontier int64, maxAhead int) int {
	if s == nil || lane < 0 || maxAhead < 0 || s.inFlightLane == nil {
		return 0
	}
	capHi := frontier + int64(maxAhead)
	freed := 0
	for h, l := range s.inFlightLane {
		if l != lane || h <= frontier {
			continue
		}
		if h > capHi {
			s.clearInFlightHeightLocked(h)
			freed++
		}
	}
	if freed > 0 {
		s.idleFull = false
	}
	return freed
}

// reserveHoleClaimSlotsLocked frees ahead in-flight on this lane so tip+1 remains claimable.
// Dual-queue: free only the farthest heights until the lane has room for one hole batch -
// never collapse the entire ahead stripe window (old budget-reserve distance wipe).
// Caller must hold s.mu.
func (s *progressiveRawState) reserveHoleClaimSlotsLocked(bs *BlockStoreCtx, lane int, frontier int64, batchCap int) int {
	if s == nil || lane < 0 || frontier < 0 || batchCap < 1 {
		return 0
	}
	if _, busy := s.inFlight[frontier]; busy {
		return 0
	}
	reserve := s.holeFillBatchSizeLocked(frontier, batchCap)
	if reserve < 1 {
		reserve = 1
	}
	if reserve > batchCap {
		reserve = batchCap
	}
	ahead := 0
	var farthest []int64
	for h, l := range s.inFlightLane {
		if l != lane || h <= frontier {
			continue
		}
		ahead++
		farthest = append(farthest, h)
	}
	maxAhead := batchCap - reserve
	if maxAhead < 0 {
		maxAhead = 0
	}
	if ahead <= maxAhead {
		return 0
	}
	// Drop farthest first until ahead fits beside the hole reserve.
	sort.Slice(farthest, func(i, j int) bool { return farthest[i] > farthest[j] })
	need := ahead - maxAhead
	freed := 0
	for i := 0; i < need && i < len(farthest); i++ {
		h := farthest[i]
		s.clearInFlightHeightLocked(h)
		freed++
	}
	if freed > 0 {
		s.idleFull = false
	}
	return freed
}

// trimAheadHeightsToCountLocked drops farthest heights above frontier until at most maxCount
// ahead claims remain. Used when tip+1 is free so lanes cannot monopolize getdata forever.
// Caller must hold s.mu.
func (s *progressiveRawState) trimAheadHeightsToCountLocked(frontier int64, maxCount int) int {
	if s == nil || s.inFlightLane == nil || maxCount < 0 {
		return 0
	}
	var ahead []int64
	for h := range s.inFlightLane {
		if h > frontier {
			ahead = append(ahead, h)
		}
	}
	if len(ahead) <= maxCount {
		return 0
	}
	sort.Slice(ahead, func(i, j int) bool { return ahead[i] > ahead[j] })
	need := len(ahead) - maxCount
	freed := 0
	for i := 0; i < need; i++ {
		h := ahead[i]
		s.clearInFlightHeightLocked(h)
		freed++
	}
	if freed > 0 {
		s.idleFull = false
	}
	return freed
}

// cancelOneAheadOnlyBatchLocked cancels a single activeBatch whose lane owns no tip+1 claim
// so startBatch can issue contiguous+1 getdata. Returns 1 if a batch was canceled.
// Caller must hold s.mu.
func (s *progressiveRawState) cancelOneAheadOnlyBatchLocked(frontier int64) int {
	if s == nil || len(s.activeBatch) == 0 {
		return 0
	}
	holeLane := -1
	if s.inFlightLane != nil {
		if l, ok := s.inFlightLane[frontier]; ok {
			holeLane = l
		}
	}
	// Prefer canceling a lane that only owns heights strictly ahead of the hole.
	bestLane := -1
	bestMin := int64(1 << 62)
	for lane := range s.activeBatch {
		if lane == holeLane {
			continue
		}
		ownsHole := false
		minH := int64(1 << 62)
		hasAny := false
		for h, l := range s.inFlightLane {
			if l != lane {
				continue
			}
			hasAny = true
			if h == frontier {
				ownsHole = true
				break
			}
			if h < minH {
				minH = h
			}
		}
		if ownsHole {
			continue
		}
		// Prefer lanes with higher min height (farther ahead) or empty inFlight (hung slot).
		score := minH
		if !hasAny {
			score = 1 << 61
		}
		if bestLane < 0 || score > bestMin {
			bestLane = lane
			bestMin = score
		}
	}
	if bestLane < 0 {
		return 0
	}
	slot := s.activeBatch[bestLane]
	if slot != nil && slot.cancel != nil {
		slot.cancel()
	}
	delete(s.activeBatch, bestLane)
	// Free that lane's ahead claims so another worker can take tip+1.
	for h, l := range s.inFlightLane {
		if l != bestLane || h < frontier {
			continue
		}
		s.clearInFlightHeightLocked(h)
	}
	s.idleFull = false
	return 1
}

func (s *progressiveRawState) rebalanceAheadForHoleLocked(bs *BlockStoreCtx) int {
	if bs == nil {
		return 0
	}
	cont := bs.ContiguousRawHeight()
	if cont < 0 {
		return 0
	}
	frontier := cont + 1
	holeFree := true
	if _, ok := s.inFlight[frontier]; ok {
		holeFree = false
	}
	if !s.throughputBoostActiveLocked(bs) && !holeFree {
		return 0
	}
	workers := s.syncWorkers
	if workers < 1 {
		workers = 1
	}
	totalFreed := 0
	seen := map[int]struct{}{}
	if holeFree {
		// MemeBlocks: keep a fat ahead window (up to maxIBDFetchWindow). Do not shred
		// the pipeline with empty-streak cancel storms - hole race + stall rotate fix tip+1.
		maxAheadCount := maxIBDFetchWindow
		if maxAheadCount > 1024 {
			maxAheadCount = 1024
		}
		totalFreed += s.trimAheadHeightsToCountLocked(frontier, maxAheadCount)
		// Free one ahead-only activeBatch slot so tip+1 can start without wiping the pipeline.
		totalFreed += s.cancelOneAheadOnlyBatchLocked(frontier)
		s.idleFull = false
		s.signalHoleReclaimLocked()
		return totalFreed
	}
	maxAhead := ibdBoostMaxAheadInFlight
	for lane := range s.laneAddr {
		seen[lane] = struct{}{}
		totalFreed += s.trimLaneAheadOfFrontierLocked(lane, frontier, maxAhead)
	}
	for lane := 0; lane < workers; lane++ {
		if _, ok := seen[lane]; ok {
			continue
		}
		totalFreed += s.trimLaneAheadOfFrontierLocked(lane, frontier, maxAhead)
	}
	return totalFreed
}

func (s *progressiveRawState) applyThroughputBoostLocked(bs *BlockStoreCtx) int {
	// Boost must NOT hard-cap every lane budget (that caused multi-day throughput collapse).
	// Only rebalance far-ahead claims so bandwidth serves the contiguous hole.
	totalFreed := s.rebalanceAheadForHoleLocked(bs)
	s.idleFull = false
	return totalFreed
}

// MaybeBoostIBDThroughput keeps stored/min above the height-adaptive target during deep body IBD
// by refreshing peers, racing the hole, and soft-releasing head-of-line stalls sooner.
func MaybeBoostIBDThroughput(
	mw *MsgWriter,
	pm *PeerMgr,
	raw *progressiveRawState,
	bs *BlockStoreCtx,
	assist *BlockAssistCandidates,
	feed *PeerDiscoveryFeed,
	discovered []string,
	scorer *BlockPeerScorer,
	added []string,
	lastBoost *time.Time,
	lastAssistRefresh *time.Time,
	launch func() BlockAssistLaunchParams,
	refreshDiscovery func() []string,
) {
	if raw == nil || lastBoost == nil || bs == nil || !BodiesBehindHeaders(bs) {
		return
	}
	raw.mu.Lock()
	seek := raw.shouldSeekThroughputBoostLocked(bs)
	arm := seek && raw.shouldArmThroughputBoostLeversLocked(bs)
	inBoost := raw.throughputBoostActiveLocked(bs)
	raw.mu.Unlock()
	if !seek {
		return
	}
	if inBoost {
		return // finite window already active; do not re-log / re-trim every tick
	}
	// Aggressive levers cool down so mid-chain runs below target do not soft-stall forever.
	if arm && !lastBoost.IsZero() && time.Since(*lastBoost) < ibdThroughputBoostCooldown {
		arm = false
	}
	if arm {
		if !lastBoost.IsZero() && time.Since(*lastBoost) < ibdThroughputBoostInterval {
			return
		}
		*lastBoost = time.Now()
	} else if lastAssistRefresh != nil && !lastAssistRefresh.IsZero() && time.Since(*lastAssistRefresh) < ibdThroughputBoostInterval {
		return
	}

	raw.mu.Lock()
	shortBPM := raw.recentShortContiguousBlocksPerMinuteLocked()
	longBPM := raw.recentContiguousBlocksPerMinuteLocked()
	target := raw.throughputTargetBPMLocked(bs)
	freed := 0
	if arm {
		raw.throughputBoostUntil = time.Now().Add(ibdThroughputBoostDuration)
		freed = raw.applyThroughputBoostLocked(bs)
	} else {
		// Seek-only: still enforce Core tip+1 claimability when the hole is orphaned
		// under ahead in-flight (boost arming is rate-gated; the hole must not wait).
		cont0 := int64(-1)
		if bs != nil {
			cont0 = bs.ContiguousRawHeight()
		}
		if cont0 >= 0 {
			frontier := cont0 + 1
			if _, ok := raw.inFlight[frontier]; !ok {
				freed = raw.rebalanceAheadForHoleLocked(bs)
			}
		}
	}
	raw.mu.Unlock()

	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	holeInFlight := false
	aheadN := 0
	raw.mu.Lock()
	if _, ok := raw.inFlight[hole]; ok {
		holeInFlight = true
	}
	for h := range raw.inFlight {
		if h > hole {
			aheadN++
		}
	}
	softPeer := raw.softStallPeer
	raw.mu.Unlock()

	if arm {
		raw.ensureBodyDownloadArmed(bs)
		raw.realignProbeToLowestMissing(bs)

		var book *AddrBook
		if pm != nil {
			book = addrBookFromPeerMgr(pm)
		}
		if scorer != nil {
			if peer, stalled := raw.maybePenalizeStallingPeer(bs, scorer, book); stalled && peer != "" {
				applog.Line("block", fmt.Sprintf("IBD throughput boost: hole stall recovery on peer %s", peer))
			} else if stalled {
				applog.Line("block", "IBD throughput boost: released contiguous hole for reclaim")
			}
		}
		if refreshDiscovery != nil {
			if fresh := refreshDiscovery(); len(fresh) > 0 {
				discovered = fresh
			}
		}
		// Prefer DNS/seed refresh over getaddr on the primary during hole race -
		// getaddr on a busy download socket was aborting the primary every boost tick.
		assistN := 0
		if assist != nil {
			assistN = assist.Len()
		}
		if assistN < 32 {
			RequestGetAddrFromPeers(mw, pm)
		} else {
			applog.Debug("ibd", "hole race: skip getaddr (assist_pool="+strconv.Itoa(assistN)+")")
		}
		if assist != nil {
			before := assist.Len()
			RefreshBlockAssistPool(assist, DiscoverySnapshot(feed, discovered), pm, scorer, bs, added)
			if lastAssistRefresh != nil {
				*lastAssistRefresh = time.Now()
			}
			after := assist.Len()
			if after != before {
				applog.Line("block", fmt.Sprintf("IBD throughput boost: assist pool %d → %d", before, after))
			}
		}
		if launch != nil {
			MaybeEnsureBlockAssistWorkers(launch())
		}
	} else if lastAssistRefresh != nil {
		// Seek-only: do NOT spam getaddr on every download socket (was aborting primary).
		*lastAssistRefresh = time.Now()
	}

	mode := "assist refresh"
	if arm {
		mode = "racing hole (finite window)"
	}
	msg := fmt.Sprintf("IBD throughput boost: contig/min short=%.0f long=%.0f (target %.0f @ h=%d); %s; hole=%d inflight=%v ahead=%d",
		shortBPM, longBPM, target, cont, mode, hole, holeInFlight, aheadN)
	if softPeer != "" {
		msg += " softStallPeer=" + softPeer
	}
	if freed > 0 {
		msg += fmt.Sprintf("; trimmed %d far-ahead claim(s)", freed)
	}
	if arm {
		applog.Line("block", msg)
		applog.Debug("ibd", msg)
	} else {
		// Seek-only is noisy at info; keep debug for operators who enable IBD debug.
		applog.Debug("ibd", msg)
	}
}
