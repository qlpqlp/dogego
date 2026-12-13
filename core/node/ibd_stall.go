// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"sync/atomic"
	"time"

	"dogego/applog"
)

// ibdStallRecoverUnixNano is shared across the throughput governor and the main
// P2P loop so the two callers cannot fire stall recovery on independent clocks.
var ibdStallRecoverUnixNano atomic.Int64

// ibdStallNoBlockInterval triggers peer refresh when no raw block was stored for this long during IBD.
const ibdStallNoBlockInterval = 15 * time.Minute

const ibdStallNoBlockIntervalEarly = 5 * time.Minute

// ibdStallNoBlockIntervalMid applies during deep body IBD (stored bodies well ahead of headers gap window).
const ibdStallNoBlockIntervalMid = 10 * time.Minute

// ibdStallNoBlockIntervalGenesis applies while height 0 body is missing (pruned-peer rotation must happen quickly).
const ibdStallNoBlockIntervalGenesis = 2 * time.Minute

// ibdStallNoBlockIntervalBodyOnly applies when chainActive caught up but bodies still lag headers
// (post-connect body IBD; stub-pruned peers need faster peer rotation than deep bulk download).
const ibdStallNoBlockIntervalBodyOnly = 90 * time.Second

// ibdStallNoBlockIntervalZeroInflight applies when bodies lag but no getdata claims are outstanding
// (assist/primary stopped issuing batches - recover faster than the mid-IBD 5 to 10 min windows).
const ibdStallNoBlockIntervalZeroInflight = 45 * time.Second

// ibdStallNoBlockIntervalZeroStored applies when this process has stored no blocks yet but bodies lag headers.
const ibdStallNoBlockIntervalZeroStored = 5 * time.Minute

func ibdLastStallRecoverAt() time.Time {
	n := ibdStallRecoverUnixNano.Load()
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

func noteIBDStallRecover() {
	ibdStallRecoverUnixNano.Store(time.Now().UnixNano())
}

func resetIBDStallRecoverForTests() {
	ibdStallRecoverUnixNano.Store(0)
}

// resetIBDStallRecoverClock forgets the last recovery stamp so MaybeRecoverIBDStall
// may run on its next tick. Used after sleep/hibernate: an interval measured before
// the wall clock jump says nothing about the mesh that exists after it.
func resetIBDStallRecoverClock() {
	ibdStallRecoverUnixNano.Store(0)
}

func connectCatchUpComplete(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Utxo == nil {
		return false
	}
	return ConnectCatchUpLag(bs, bs.Utxo) == 0
}

func ibdStallRecoverInterval(bs *BlockStoreCtx, snap map[string]interface{}) time.Duration {
	if bs != nil && NeedsGenesisBlock(bs) {
		return ibdStallNoBlockIntervalGenesis
	}
	// MemeBlocks stallLoop: if bodies lag headers, recover after maxStallDuration (45s).
	if bs != nil && BodiesBehindHeaders(bs) {
		if stored, ok := snap["blocks_stored_ibd"].(int64); ok && stored == 0 {
			if cont := bs.ContiguousRawHeight(); cont >= 1000 {
				return ibdStallNoBlockIntervalZeroStored
			}
		}
		return ibdMaxStallDuration
	}
	if bs != nil && connectCatchUpComplete(bs) && BodiesBehindHeaders(bs) {
		return ibdStallNoBlockIntervalBodyOnly
	}
	if bs == nil || bs.Journal == nil {
		return ibdStallNoBlockInterval
	}
	return ibdStallNoBlockInterval
}

// MaybeRecoverIBDStall requests more peers and refreshes the assist pool when block download appears stuck.
func MaybeRecoverIBDStall(
	mw *MsgWriter,
	pm *PeerMgr,
	raw *progressiveRawState,
	bs *BlockStoreCtx,
	assist *BlockAssistCandidates,
	feed *PeerDiscoveryFeed,
	discovered []string,
	scorer *BlockPeerScorer,
	added []string,
	lastRecover *time.Time,
	launch func() BlockAssistLaunchParams,
	refreshDiscovery func() []string,
	ensureAssist func(),
) {
	if raw == nil || lastRecover == nil || bs == nil || !BodiesBehindHeaders(bs) {
		return
	}
	raw.ensureBodyDownloadArmed(bs)
	// btcd fetchHeaderBlocks walks from the fork to the header tip and skips only
	// hashes still in requestedBlocks. Any in-flight map entry used to skip that
	// walk entirely (live: 6 claims, 0 read loops, contiguous frozen 21 behind).
	if n := raw.fetchMissingHeaderBlocks(bs, mw, pm); n > 0 {
		applog.Line("block", fmt.Sprintf("headers ahead of bodies: getdata for %d block(s) from contiguous %d", n, bs.ContiguousRawHeight()))
		return
	}
	zeroInflight := !raw.hasInFlightHeights()
	// Non-blocking snapshot: a blocking Lock here stalled claimBatch while the
	// WebUI overlay also wanted the same mutex, which then looked like a 45s stall.
	snap := raw.snapshotForUI()
	if len(snap) == 0 {
		return
	}
	stallWait := ibdStallRecoverInterval(bs, snap)
	if zeroInflight && stallWait > ibdStallNoBlockIntervalZeroInflight {
		stallWait = ibdStallNoBlockIntervalZeroInflight
	}
	if last := ibdLastStallRecoverAt(); !last.IsZero() && time.Since(last) < stallWait {
		return
	}
	if !lastRecover.IsZero() && time.Since(*lastRecover) < stallWait {
		return
	}
	lastUnix, _ := snap["last_block_stored_at"].(int64)
	if contigUnix, ok := snap["last_contiguous_advance_at"].(int64); ok && contigUnix > 0 {
		// Ahead stores must not hide a frozen contiguous hole. Recovery waits on
		// the last time tip+1 actually landed, not the last out-of-order body.
		lastUnix = contigUnix
	}
	if lastUnix > 0 && time.Since(time.Unix(lastUnix, 0)) < stallWait {
		return
	}
	// Grace period at IBD start before the first stored block.
	if lastUnix == 0 {
		if started, ok := snap["ibd_elapsed_sec"].(int64); ok && started >= 0 && started < int64(stallWait.Seconds()) {
			return
		}
		if stored, ok := snap["blocks_stored_ibd"].(int64); ok && stored == 0 {
			if elapsed, ok := snap["ibd_elapsed_sec"].(int64); ok && elapsed >= 0 && elapsed < int64(stallWait.Seconds()) {
				return
			}
		}
	}
	var book *AddrBook
	if pm != nil {
		book = addrBookFromPeerMgr(pm)
	}
	if scorer != nil {
		_, _ = raw.maybePenalizeStallingPeer(bs, scorer, book)
	}
	*lastRecover = time.Now()
	noteIBDStallRecover()
	applog.Line("block", "IBD stall: no recent block progress; realigning sync cursor and refreshing peers")
	// Rotate only the contiguous-hole peer. Dropping every inflight lane collapsed
	// assist TCP sessions to zero while ahead getdata was still in flight.
	if n := raw.rotateStalledHolePeers(bs, scorer, book); n > 0 {
		applog.Line("block", fmt.Sprintf("IBD stall recovery: rotated %d hole/inflight peer(s) (MemeBlocks stallLoop)", n))
	}
	if bs != nil {
		if err := EnsureLocalGenesis(bs); err != nil {
			applog.Line("block", "IBD stall local genesis: "+err.Error())
		}
		ReconcileGenesisWithContiguous(bs)
	}
	if bs != nil {
		if gap := ConnectBodyGapHeight(bs); gap >= 0 {
			if bs.utxoAheadOfStoredBodies() {
				bs.recoverBodiesOnConnectGap(gap)
			} else {
				bs.recoverBodiesOnConnectGapFull(gap)
			}
		}
		prev := bs.ContiguousRawHeight()
		var refreshed int64
		if bs.utxoAheadOfStoredBodies() {
			refreshed = bs.RampReplayContiguousFromDisk()
		} else {
			refreshed = bs.RefreshContiguousTip()
		}
		if refreshed > prev {
			applog.Line("block", fmt.Sprintf("IBD stall recovery: contiguous tip %d -> %d", prev, refreshed))
		}
	}
	raw.realignProbeToLowestMissing(bs)
	// Stale below-contiguous claims look like "busy download" but never fill tip+1.
	if freed, canceled := raw.unstickStaleBelowContiguous(bs); freed > 0 || canceled > 0 {
		applog.Line("block", fmt.Sprintf("IBD stall recovery: released %d stale below-contiguous height(s); canceled %d hung batch(es)", freed, canceled))
	}
	// Zero-claim deadlock: soft-stall / pipelined getdata can leave activeBatch slots held
	// while inFlight heights are empty. Stall recovery used to refresh peers without canceling
	// those batches, so startBatch failed forever and contig froze with peers still up.
	if !raw.hasInFlightHeights() {
		n := raw.cancelAllActiveBatches()
		if n > 0 {
			applog.Line("block", fmt.Sprintf("IBD stall recovery: canceled %d hung getdata batch(es) (zero in-flight heights)", n))
		}
		// Deep zero-inflight stall: clear hole soft-miss / ghost frontier claims so tip+1
		// becomes claimable again without requiring a process restart.
		frontier := bs.ContiguousRawHeight() + 1
		if bs.ContiguousRawHeight() < 0 {
			frontier = 0
		}
		raw.mu.Lock()
		if raw.heightPeerMiss != nil {
			delete(raw.heightPeerMiss, frontier)
		}
		raw.clearFrontierClaimsLocked(frontier)
		raw.orphanHoleSince = time.Time{}
		raw.softStallPeer = ""
		raw.softStallAt = time.Time{}
		raw.softStallCount = 0
		raw.softStallFrontier = frontier
		raw.idleFull = false
		raw.signalHoleReclaimLocked()
		raw.mu.Unlock()
		applog.Line("block", fmt.Sprintf("IBD stall recovery: cleared hole soft-state at height %d (auto-reclaim without process restart)", frontier))
	} else {
		// Ahead in-flight with an orphaned hole: free tip+1 claim slots (Core always
		// requests the first missing block before filling the rest of the window).
		raw.mu.Lock()
		freed := raw.rebalanceAheadForHoleLocked(bs)
		raw.mu.Unlock()
		if freed > 0 {
			applog.Line("block", fmt.Sprintf("IBD stall recovery: freed %d ahead in-flight height(s) to reclaim contiguous hole", freed))
		}
	}
	if refreshDiscovery != nil {
		if fresh := refreshDiscovery(); len(fresh) > 0 {
			discovered = fresh
		}
	}
	RequestGetAddrFromPeers(mw, pm)
	// Do not rebuild a working dial pool. Refresh used to replace ~15k learned
	// addrs with a /16-spread subset (~600), then workers could not redial.
	if assist != nil && assist.Len() == 0 {
		RefreshBlockAssistPool(assist, DiscoverySnapshot(feed, discovered), pm, scorer, bs, added)
	}
	if n := raw.requestHoleFromLivePeers(bs, mw, pm); n > 0 {
		applog.Line("block", fmt.Sprintf("IBD stall recovery: requested %d missing block(s) on a live peer (contiguous hole was free)", n))
	}
	if ensureAssist != nil {
		ensureAssist()
	}
	if launch != nil {
		p := launch()
		if p.Candidates != nil && p.Candidates.Len() > 0 {
			MaybeEnsureBlockAssistWorkers(p)
		}
	}
}

// rotateStalledHolePeers implements MemeBlocks handleStallSample: when contiguous
// bodies stop advancing past ibdMaxStallDuration, free claims held by hole peers
// and disconnect those sessions only. Ahead inflight lanes keep downloading.
func (s *progressiveRawState) rotateStalledHolePeers(bs *BlockStoreCtx, _ *BlockPeerScorer, _ *AddrBook) int {
	if s == nil || bs == nil || !BodiesBehindHeaders(bs) {
		return 0
	}
	cont := bs.ContiguousRawHeight()
	s.mu.Lock()
	stalled := false
	if !s.lastStoredAt.IsZero() && time.Since(s.lastStoredAt) >= ibdMaxStallDuration {
		stalled = true
	} else if s.lastStoredAt.IsZero() && !s.ibdStarted.IsZero() && time.Since(s.ibdStarted) >= ibdMaxStallDuration {
		stalled = true
	}
	if !stalled {
		s.mu.Unlock()
		return 0
	}
	frontier := cont + 1
	if cont < 0 {
		frontier = 0
	}
	holeHi := frontier + int64(holeRace) - 1
	dropLanes := map[int]struct{}{}
	for h, lane := range s.inFlightLane {
		if h >= frontier && h <= holeHi {
			dropLanes[lane] = struct{}{}
		}
	}
	if len(dropLanes) == 0 {
		s.mu.Unlock()
		return 0
	}
	peers := make([]string, 0, len(dropLanes))
	for lane := range dropLanes {
		addr := ""
		if s.laneAddr != nil {
			addr = s.laneAddr[lane]
		}
		for h, l := range s.inFlightLane {
			if l != lane {
				continue
			}
			s.clearInFlightHeightLocked(h)
		}
		if slot := s.activeBatch[lane]; slot != nil && slot.cancel != nil {
			slot.cancel()
		}
		delete(s.activeBatch, lane)
		if addr != "" {
			peers = append(peers, addr)
			s.lastStallPeer = addr
			s.lastStallAt = time.Now()
		}
	}
	s.idleFull = false
	s.signalHoleReclaimLocked()
	s.mu.Unlock()
	for _, addr := range peers {
		// Drop the stuck hole TCP session so another lane can reclaim tip+1.
		// Do not 10-minute cooldown (hard penalty): that is what emptied assist
		// after a 45s hole stall while the rest of the mesh was still useful.
		dropDownloadPeer(addr)
		NoteBlockPeerDisconnect(addr, fmt.Sprintf("memeblocks stall rotate (>%s no contiguous progress)", ibdMaxStallDuration))
	}
	return len(peers)
}
