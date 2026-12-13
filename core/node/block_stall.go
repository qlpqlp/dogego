// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"dogego/applog"
)

// ErrBlockDownloadStall is returned when Core BLOCK_STALLING_TIMEOUT fires on the frontier height.
var ErrBlockDownloadStall = errors.New("block download stall")

// Core net_processing.cpp BLOCK_STALLING_TIMEOUT_* (Bitcoin Core PR #25880 adaptive stall).
// Default 2s near tip; doubles on each stall disconnect (capped); halves when contiguous tip advances.
// Deep body IBD uses a higher floor: Core's 2s thrash-disconnects productive peers mid-chain
// (live: burst then ahead=0 / inflight=0 after "held tip+1 >2s" releases the whole lane pipeline).
const blockStallingTimeout = 2 * time.Second
const blockStallingTimeoutDefault = blockStallingTimeout
const blockStallingTimeoutMax = 64 * time.Second
const blockStallingTimeoutBodyIBDFloor = 20 * time.Second // MemeBlocks inflightTimeout
const blockStallingTimeoutBodyIBDCap = 45 * time.Second   // MemeBlocks maxStallDuration
const deepBodyIBDLagHeights = int64(10_000)               // header-recovery / deep-IBD heuristics
// orphanHoleReclaimLogMin spaces identical "free hole" reclaim lines; near-tip floors
// otherwise spam the console every stall tick without helping getdata.
const orphanHoleReclaimLogMin = 30 * time.Second
const orphanHoleReclaimBackoffCap = 30 * time.Second

// Legacy snapshot aliases (body IBD no longer uses a fixed longer soft-stall window).
const blockStallingTimeoutBodyIBD = blockStallingTimeoutMax
const blockStallingTimeoutBodyIBDEarly = blockStallingTimeoutDefault

// blockStallingTimeoutFor returns the near-tip / unset-state default (2s).
// Live IBD uses progressiveRawState.blockStallingTimeoutFor (adaptive floor…cap).
func blockStallingTimeoutFor(bs *BlockStoreCtx) time.Duration {
	_ = bs
	return blockStallingTimeoutDefault
}

func (s *progressiveRawState) orphanHoleStallTimeoutLocked(base time.Duration) time.Duration {
	if s == nil || base <= 0 {
		return base
	}
	// Near-tip free-hole reclaim used to fire every 2s forever, canceling hung lanes and
	// flooding logs while getdata never completed. Back off while the same frontier repeats.
	n := s.orphanHoleReclaims
	if n <= 0 {
		return base
	}
	to := base
	for i := 0; i < n && to < orphanHoleReclaimBackoffCap; i++ {
		to *= 2
	}
	if to > orphanHoleReclaimBackoffCap {
		to = orphanHoleReclaimBackoffCap
	}
	return to
}

func (s *progressiveRawState) noteOrphanHoleReclaimLocked(frontier int64) {
	if s == nil {
		return
	}
	if frontier == s.orphanHoleFrontier {
		s.orphanHoleReclaims++
	} else {
		s.orphanHoleFrontier = frontier
		s.orphanHoleReclaims = 1
	}
}

func (s *progressiveRawState) clearOrphanHoleBackoffLocked(cont int64) {
	if s == nil {
		return
	}
	if s.orphanHoleFrontier >= 0 && cont >= s.orphanHoleFrontier {
		s.orphanHoleFrontier = -1
		s.orphanHoleReclaims = 0
	}
}

func (s *progressiveRawState) shouldLogOrphanHoleReclaimLocked(now time.Time) bool {
	if s == nil {
		return true
	}
	if s.lastOrphanHoleLog.IsZero() || now.Sub(s.lastOrphanHoleLog) >= orphanHoleReclaimLogMin {
		s.lastOrphanHoleLog = now
		return true
	}
	return false
}

// stallTimeoutFloorLocked is the MemeBlocks body-IBD floor (20s) while headers lead
// stored bodies, else Core's 2s near-tip default.
// Caller must hold s.mu. Prefer live tip/cont when provided via stallTimeoutFloorForLocked.
func (s *progressiveRawState) stallTimeoutFloorLocked() time.Duration {
	if s == nil {
		return blockStallingTimeoutDefault
	}
	return s.stallTimeoutFloorForLocked(s.lastTip, s.contiguousCheckpoint)
}

func (s *progressiveRawState) stallTimeoutFloorForLocked(tip, cont int64) time.Duration {
	if cont < 0 {
		cont = 0
	}
	// Any remaining body lag (not only ≥10k): keep the MemeBlocks floor so near-tip
	// orphan-hole reclaim does not cancel getdata every 2s. Live: headers at tip,
	// cont ~400 behind, reclaim thrash → ~12 blk/min. Pumps still wake before the
	// floor; only cancel/rebalance waits.
	if tip > cont {
		return blockStallingTimeoutBodyIBDFloor
	}
	return blockStallingTimeoutDefault
}

func (s *progressiveRawState) currentBlockStallingTimeoutLocked() time.Duration {
	floor := s.stallTimeoutFloorLocked()
	if s == nil || s.blockStallingTimeoutCur <= 0 {
		return floor
	}
	cur := s.blockStallingTimeoutCur
	if cur < floor {
		cur = floor
	}
	if cur > blockStallingTimeoutMax {
		return blockStallingTimeoutMax
	}
	return cur
}

// blockStallingTimeoutFor returns Core adaptive BLOCK_STALLING_TIMEOUT for this sync state.
func (s *progressiveRawState) blockStallingTimeoutFor(bs *BlockStoreCtx) time.Duration {
	if s == nil {
		return blockStallingTimeoutDefault
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	to := s.currentBlockStallingTimeoutLocked()
	// Throughput boost: tighten toward a faster hole disconnect (still hard-disconnect, not soft-stall).
	// Deep body IBD keeps MemeBlocks timeouts - a 12s boost cap thrashed delivering peers.
	if s.throughputBoostActiveLocked(bs) && to > ibdHoleBoostStallAfter && s.stallTimeoutFloorLocked() < blockStallingTimeoutBodyIBDFloor {
		return ibdHoleBoostStallAfter
	}
	return to
}

// noteBlockStallingDisconnectLocked doubles the stall timeout (Core: after disconnecting a staller).
// Caller must hold s.mu.
func (s *progressiveRawState) noteBlockStallingDisconnectLocked() {
	if s == nil {
		return
	}
	floor := s.stallTimeoutFloorLocked()
	cur := s.currentBlockStallingTimeoutLocked()
	next := cur * 2
	// Body IBD: never sit a full minute on a dead tip+1 peer (live stuck at 64s with ~2 blk/min).
	maxTO := blockStallingTimeoutBodyIBDCap
	if next > maxTO {
		next = maxTO
	}
	if next < floor {
		next = floor
	}
	s.blockStallingTimeoutCur = next
}

// noteContiguousProgressStallTimeoutLocked halves the stall timeout toward the IBD floor
// (Core: after contiguous tip advance). Caller must hold s.mu.
func (s *progressiveRawState) noteContiguousProgressStallTimeoutLocked() {
	if s == nil {
		return
	}
	floor := s.stallTimeoutFloorLocked()
	cur := s.currentBlockStallingTimeoutLocked()
	if cur <= floor {
		s.blockStallingTimeoutCur = floor
		return
	}
	next := cur / 2
	if next < floor {
		next = floor
	}
	s.blockStallingTimeoutCur = next
}

func (s *progressiveRawState) noteLanePeer(lane int, peer string) {
	if s == nil || lane < 0 || peer == "" {
		return
	}
	s.mu.Lock()
	if s.laneAddr == nil {
		s.laneAddr = make(map[int]string)
	}
	s.laneAddr[lane] = peer
	s.mu.Unlock()
}

func (s *progressiveRawState) ensureHoleReclaimNotifyLocked() {
	if s.holeReclaimNotify == nil {
		s.holeReclaimNotify = make(chan struct{})
	}
}

// signalHoleReclaimLocked wakes assist/primary pumps so another lane can claim contiguous+1.
// Caller must hold s.mu.
func (s *progressiveRawState) signalHoleReclaimLocked() {
	s.ensureHoleReclaimNotifyLocked()
	select {
	case <-s.holeReclaimNotify:
	default:
		close(s.holeReclaimNotify)
	}
	s.holeReclaimNotify = make(chan struct{})
}

// HoleReclaimWaitCh returns a channel that closes when stall recovery frees the frontier hole.
func (s *progressiveRawState) HoleReclaimWaitCh() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureHoleReclaimNotifyLocked()
	return s.holeReclaimNotify
}

// HoleReclaimPending reports whether a recent stall freed the hole and reclaim should run.
func (s *progressiveRawState) HoleReclaimPending() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.softStallFrontier >= 0
}

// clearSoftStallIfAdvancedLocked clears hole-reclaim markers once contiguous passes the hole.
// Caller must hold s.mu.
func (s *progressiveRawState) clearSoftStallIfAdvancedLocked(cont int64) {
	if s.softStallFrontier < 0 {
		return
	}
	if cont < 0 || cont >= s.softStallFrontier {
		s.softStallFrontier = -1
		s.softStallPeer = ""
		s.softStallAt = time.Time{}
		s.softStallCount = 0
	}
}

// maybePenalizeStallingPeer applies Core BLOCK_STALLING_TIMEOUT on the contiguous tip+1 peer
// only (the height that blocks stored-body / validation-window progress). After the adaptive
// timeout: disconnect, free that peer's claims, and wake other lanes to reassign getdata.
//
// When tip+1 is free but bodies still lag the header tip (ahead-only in-flight), an orphan-hole
// timer rebalances ahead claims so gap-fill can resume.
func (s *progressiveRawState) maybePenalizeStallingPeer(bs *BlockStoreCtx, scorer *BlockPeerScorer, book *AddrBook) (peer string, stalled bool) {
	if s == nil || bs == nil || scorer == nil {
		return "", false
	}
	s.mu.Lock()
	if len(s.inFlight) == 0 {
		s.stallingSince = time.Time{}
		cont := bs.ContiguousRawHeight()
		headerTip := s.lastTip
		if bs.Journal != nil {
			if tip, err := bs.Journal.TipHeight(); err == nil && tip >= 0 {
				headerTip = tip
			}
		}
		bodiesLag := headerTip > cont
		if !bodiesLag {
			s.orphanHoleSince = time.Time{}
			s.softStallFrontier = -1
			s.softStallPeer = ""
			s.softStallAt = time.Time{}
			s.softStallCount = 0
			s.clearOrphanHoleBackoffLocked(cont)
			s.mu.Unlock()
			return "", false
		}
		// Dual-queue: hole free + ahead=0 while bodies lag headers still needs reclaim wake.
		// Previously this early-return left pumps idle forever.
		frontier := cont + 1
		if cont < 0 {
			frontier = 0
		}
		s.clearOrphanHoleBackoffLocked(cont)
		now := time.Now()
		if s.orphanHoleSince.IsZero() {
			s.orphanHoleSince = now
			s.idleFull = false
			s.signalHoleReclaimLocked()
			s.mu.Unlock()
			return "", false
		}
		stallTO := s.orphanHoleStallTimeoutLocked(s.currentBlockStallingTimeoutLocked())
		if s.throughputBoostActiveLocked(bs) && stallTO > ibdHoleBoostStallAfter && s.stallTimeoutFloorLocked() < blockStallingTimeoutBodyIBDFloor {
			stallTO = ibdHoleBoostStallAfter
		}
		if now.Sub(s.orphanHoleSince) < stallTO {
			s.idleFull = false
			s.signalHoleReclaimLocked()
			s.mu.Unlock()
			return "", false
		}
		if s.heightPeerMiss != nil {
			delete(s.heightPeerMiss, frontier)
		}
		s.clearFrontierClaimsLocked(frontier)
		s.softStallPeer = ""
		s.softStallAt = time.Time{}
		s.softStallCount = 0
		s.orphanHoleSince = time.Time{}
		s.idleFull = false
		s.softStallFrontier = frontier
		s.noteOrphanHoleReclaimLocked(frontier)
		// Zero in-flight + free hole: cancel hung activeBatch slots so startBatch can run.
		// Wake alone is not enough when pipelined getdata left cancel-held lanes with empty inFlight.
		hung := 0
		for lane, slot := range s.activeBatch {
			if slot != nil && slot.cancel != nil {
				slot.cancel()
				hung++
			}
			delete(s.activeBatch, lane)
		}
		logReclaim := s.shouldLogOrphanHoleReclaimLocked(now)
		s.signalHoleReclaimLocked()
		s.mu.Unlock()
		bs.RefreshContiguousTip()
		if bs.utxoAheadOfStoredBodies() {
			bs.RampReplayContiguousFromDisk()
		}
		if logReclaim {
			msg := fmt.Sprintf("orphan hole reclaim: contiguous+1 height %s free with ahead=0 while bodies lag headers; cleared miss/softStall; woke claim pumps after %s", formatInt64(frontier), stallTO)
			if hung > 0 {
				msg += fmt.Sprintf("; canceled %d hung getdata batch(es)", hung)
			}
			applog.Line("block", msg)
		}
		return "", false
	}
	cont := bs.ContiguousRawHeight()
	frontier := cont + 1
	if cont < 0 {
		frontier = 0
	}
	s.clearSoftStallIfAdvancedLocked(cont)
	// Core: only the peer holding tip+1 (contiguous+1) is a block-download staller.
	// Ahead in-flight heights do not start or fire this timeout.
	if _, blocked := s.inFlight[frontier]; !blocked {
		s.stallingSince = time.Time{}
		headerTip := s.lastTip
		if bs.Journal != nil {
			if tip, err := bs.Journal.TipHeight(); err == nil && tip >= 0 {
				headerTip = tip
			}
		}
		bodiesLag := headerTip > cont
		if !bodiesLag {
			s.orphanHoleSince = time.Time{}
			s.clearOrphanHoleBackoffLocked(cont)
			s.mu.Unlock()
			return "", false
		}
		s.clearOrphanHoleBackoffLocked(cont)
		now := time.Now()
		if s.orphanHoleSince.IsZero() {
			s.orphanHoleSince = now
			// Wake pumps only. Canceling an ahead batch here raced tip+1 claims: every time
			// orphanHoleSince was cleared (2s near-tip floor from stale checkpoint) we nuked a
			// live getdata and logged context canceled storms at the same height.
			s.idleFull = false
			s.signalHoleReclaimLocked()
			s.mu.Unlock()
			return "", false
		}
		stallTO := s.orphanHoleStallTimeoutLocked(s.currentBlockStallingTimeoutLocked())
		floor := s.stallTimeoutFloorForLocked(headerTip, cont)
		if s.throughputBoostActiveLocked(bs) && stallTO > ibdHoleBoostStallAfter && floor < blockStallingTimeoutBodyIBDFloor {
			stallTO = ibdHoleBoostStallAfter
		}
		// Deep IBD: respect the live tip/cont floor (not a stale contiguousCheckpoint).
		if stallTO < floor {
			stallTO = floor
		}
		if now.Sub(s.orphanHoleSince) < stallTO {
			s.signalHoleReclaimLocked()
			s.mu.Unlock()
			return "", false
		}
		// Free hole with bodies lagging headers: clear peer-miss / soft-stall so lanes can
		// reclaim tip+1, refresh contiguous (bodies may already sit on disk), then rebalance.
		if s.heightPeerMiss != nil {
			delete(s.heightPeerMiss, frontier)
		}
		s.softStallPeer = ""
		s.softStallAt = time.Time{}
		s.softStallCount = 0
		s.orphanHoleSince = time.Time{}
		s.idleFull = false
		s.noteOrphanHoleReclaimLocked(frontier)
		staleFreed := s.releaseStaleInFlightBelowContiguousLocked(cont)
		// Cancel only hung slots with no in-flight heights, plus one ahead-only batch.
		// Canceling every activeBatch every 2s destroyed parallel download (live: 25 workers, 1 peer).
		hung := 0
		for lane, slot := range s.activeBatch {
			if s.inFlightCountForLaneLocked(lane) > 0 {
				continue
			}
			if slot != nil && slot.cancel != nil {
				slot.cancel()
				hung++
			}
			delete(s.activeBatch, lane)
		}
		hung += s.cancelOneAheadOnlyBatchLocked(frontier)
		logReclaim := s.shouldLogOrphanHoleReclaimLocked(now)
		s.mu.Unlock()

		prevCont := bs.ContiguousRawHeight()
		bs.RefreshContiguousTip()
		if bs.utxoAheadOfStoredBodies() {
			bs.RampReplayContiguousFromDisk()
		}
		newCont := bs.ContiguousRawHeight()

		s.mu.Lock()
		// Frontier may have moved after refresh; drop claims already covered + rebalance ahead.
		staleFreed += s.releaseStaleInFlightBelowContiguousLocked(newCont)
		// Force hole-starvation accounting so rebalanceAheadForHoleLocked uses the tight cap.
		if s.emptyClaimStreak < 3 {
			if _, holeBusy := s.inFlight[newCont+1]; !holeBusy && newCont >= 0 {
				aheadN := 0
				for h := range s.inFlight {
					if h > newCont+1 {
						aheadN++
					}
				}
				if aheadN > 0 {
					s.emptyClaimStreak = 3
				}
			}
		}
		freed := s.rebalanceAheadForHoleLocked(bs)
		s.signalHoleReclaimLocked()
		s.mu.Unlock()
		if newCont > prevCont {
			s.mu.Lock()
			s.clearOrphanHoleBackoffLocked(newCont)
			s.mu.Unlock()
			applog.Line("block", fmt.Sprintf("orphan hole reclaim: contiguous %s -> %s after refresh; cleared heightPeerMiss at %s; rebalanced %d ahead in-flight height(s) after %s", formatInt64(prevCont), formatInt64(newCont), formatInt64(frontier), freed, stallTO))
		} else if logReclaim {
			msg := fmt.Sprintf("orphan hole reclaim: contiguous+1 height %s free while bodies lag headers; cleared heightPeerMiss/softStall; refreshed contiguous; rebalanced %d ahead in-flight height(s) after %s", formatInt64(frontier), freed, stallTO)
			if hung > 0 {
				msg += fmt.Sprintf("; canceled %d hung getdata batch(es)", hung)
			}
			if staleFreed > 0 {
				msg += fmt.Sprintf("; released %d stale below-contiguous height(s)", staleFreed)
			}
			applog.Line("block", msg)
		}
		return "", false
	}
	// Frontier is in flight. A live read keeps the claim. A claim with no batch
	// older than holeInFlightTimeout is abandoned: Core's stall timeout would
	// reassign it. Leaving it set blocked every other peer (live: one address
	// held the only in-flight block, headers moved, no getdata).
	s.orphanHoleSince = time.Time{}
	if BodiesBehindHeaders(bs) {
		if s.frontierClaimAbandonedLocked(frontier) {
			s.clearInFlightHeightLocked(frontier)
			s.idleFull = false
			s.signalHoleReclaimLocked()
			applog.Line("block", fmt.Sprintf("released abandoned hole claim at height %s (no live getdata read)", formatInt64(frontier)))
		}
		s.stallingSince = time.Time{}
		s.mu.Unlock()
		return "", false
	}
	now := time.Now()
	if s.stallingSince.IsZero() {
		s.stallingSince = now
		s.mu.Unlock()
		return "", false
	}
	stallTO := s.currentBlockStallingTimeoutLocked()
	if s.throughputBoostActiveLocked(bs) && stallTO > ibdHoleBoostStallAfter && s.stallTimeoutFloorLocked() < blockStallingTimeoutBodyIBDFloor {
		stallTO = ibdHoleBoostStallAfter
	}
	if now.Sub(s.stallingSince) < stallTO {
		s.mu.Unlock()
		return "", false
	}
	lane := 0
	if s.inFlightLane != nil {
		if l, ok := s.inFlightLane[frontier]; ok {
			lane = l
		}
	}
	peerAddr := ""
	if s.laneAddr != nil {
		peerAddr = s.laneAddr[lane]
	}
	if slot := s.activeBatch[lane]; slot != nil && slot.cancel != nil {
		slot.cancel()
		delete(s.activeBatch, lane)
	}
	freed := 0
	if s.inFlightLane != nil {
		for h, l := range s.inFlightLane {
			if l != lane {
				continue
			}
			s.clearInFlightHeightLocked(h)
			freed++
		}
	} else {
		s.clearInFlightHeightLocked(frontier)
		freed = 1
	}
	delete(s.laneDownloadSince, lane)
	if s.laneDelivery != nil {
		delete(s.laneDelivery, lane)
	}
	if s.laneBudgetApplied != nil {
		delete(s.laneBudgetApplied, lane)
	}
	s.stallingSince = time.Time{}
	s.softStallFrontier = frontier // HoleReclaimPending until contiguous advances
	s.softStallPeer = peerAddr     // brief hole denial for this peer (mayClaimContiguousHole)
	s.softStallAt = now
	s.softStallCount = 0
	s.idleFull = false
	s.lastStallPeer = peerAddr
	s.lastStallAt = now
	s.noteBlockStallingDisconnectLocked()
	nextTO := s.currentBlockStallingTimeoutLocked()
	if s.laneBudgetProbeUntil == nil {
		s.laneBudgetProbeUntil = make(map[int]time.Time)
	}
	s.laneBudgetProbeUntil[lane] = now.Add(2 * ibdPeerDeliveryWindow)
	s.signalHoleReclaimLocked()
	s.mu.Unlock()
	if peerAddr != "" {
		penalizeBlockPeer(scorer, book, peerAddr, true)
		NoteBlockPeerDisconnect(peerAddr, "block stall at height "+formatInt64(frontier))
		s.noteIBDIncident(frontier, "", "stalled", peerAddr, "disconnect_rotate_hole")
		applog.Line("block", fmt.Sprintf("block download stall: peer %s held height %s in flight >%s without delivery; released %d in-flight height(s) and disconnecting (Core BLOCK_STALLING_TIMEOUT, next timeout %s)", peerAddr, formatInt64(frontier), stallTO, freed, nextTO))
		return peerAddr, true
	}
	s.noteIBDIncident(frontier, "", "stalled", "", "release_hole_inflight")
	applog.Line("block", "block download stall: released in-flight height "+formatInt64(frontier)+" after "+stallTO.String()+" without delivery")
	return "", true
}

func blockStallError(peer string) error {
	if peer == "" {
		return ErrBlockDownloadStall
	}
	return fmt.Errorf("%w: %s", ErrBlockDownloadStall, peer)
}

func formatInt64(n int64) string {
	return strconv.FormatInt(n, 10)
}
