// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// headerAlongsideBodyLane is the getdata claim lane for the TCP session that is
// also running getheaders. Core serves headers and blocks on the same peer.
const headerAlongsideBodyLane = maxBlockAssistWorkers + 2

// bodyIBDPumpInterval is how often the primary session proactively issues getdata during forward
// body IBD. Core's block download manager runs continuously; DogeGo previously relied only on P2P
// read idle (~4s), which starved when peers kept sending inv/ping/headers chatter.
const bodyIBDPumpInterval = 50 * time.Millisecond

// bodyIBDAssistStallRelaunch rotates block-assist workers when sessions stay up without body progress.
const bodyIBDAssistStallRelaunch = 45 * time.Second

// bodyIBDPumpBatchesPerRound is progressive getdata rounds per proactive pump tick.
const bodyIBDPumpBatchesPerRound = 4

// requestBodiesAlongsideHeaders writes one getdata window on the peer that just
// delivered headers and returns to the header read loop. Block replies are stored
// by acceptHeaderPeerBlock. A full tryFetchMissingBatches read would stall getheaders.
// peerKnown is that peer's best height (handshake, or the tip they just sent).
// Core FindNextBlocksToDownload only asks a peer for blocks its best-known header covers.
func (s *progressiveRawState) requestBodiesAlongsideHeaders(w *MsgWriter, p chain.Params, bs *BlockStoreCtx, peerKnown int64) int {
	_ = p
	return s.askBodiesNow(bs, currentLivePeerMgr(nil), w, headerAlongsideBodyLane, peerKnown)
}

// requestBodiesOnPeer writes getdata for missing bodies on one live peer and returns.
// peerKnown -1 means the caller does not know the peer's height.
func (s *progressiveRawState) requestBodiesOnPeer(w *MsgWriter, p chain.Params, bs *BlockStoreCtx, lane int) int {
	return s.requestBodiesFromPeer(w, p, bs, lane, -1)
}

// requestBodiesFromPeer is requestBodiesOnPeer capped at peerKnown.
// A peer below contiguous+1 must not reserve that height: the dedicated header
// loop was re-claiming the hole every poll from a peer still under it, so every
// taller peer skipped getdata (live: lane 26 held 6386304, header peer at 6386300).
func (s *progressiveRawState) requestBodiesFromPeer(w *MsgWriter, p chain.Params, bs *BlockStoreCtx, lane int, peerKnown int64) int {
	_ = p
	if s == nil || bs == nil || !BodiesBehindHeaders(bs) {
		return 0
	}
	if lane < 0 {
		lane = headerAlongsideBodyLane
	}
	// Drop abandoned claims before the short-peer return. A peer below the hole
	// used to leave the previous owner's mark in place forever.
	s.mu.Lock()
	s.expireStaleInFlightLocked(bs.ContiguousRawHeight())
	s.mu.Unlock()
	if peerKnown > 0 {
		s.setLanePeerHeight(lane, peerKnown)
	} else if remembered := s.lanePeerHeight(lane); remembered > 0 {
		peerKnown = remembered
	}
	if peerKnown > 0 {
		want := blockFetchWantHeight(bs)
		if want >= 0 && peerKnown < want {
			s.releaseLaneHeightsAbove(lane, peerKnown)
			return 0
		}
	}
	if w == nil {
		return 0
	}
	s.ensureBodyDownloadArmed(bs)
	// Expire every lane, not only this TCP session. A hole claimed by an assist
	// that is stuck inside getdata stayed inFlight forever, and this peer's
	// forceContiguousHoleGetData treated it as busy (live: hole free on the
	// dashboard's lane map, no getdata after the header tip moved).
	s.mu.Lock()
	s.expireStaleInFlightLocked(bs.ContiguousRawHeight())
	s.mu.Unlock()
	s.releaseStaleHeaderPeerInFlight(aheadInFlightTimeout)
	s.releaseStaleLaneInFlight(lane, asyncBodyClaimKeep)
	budget := s.shedExcessLaneInFlight(bs, lane)
	if budget < 1 {
		budget = progressiveBatchSize
	}
	if s.laneInFlightCount(lane) < budget {
		claim, ok := s.claimBatch(bs, lane)
		if ok && len(claim.hashes) > 0 {
			claim = s.trimClaimAbovePeer(claim, peerKnown)
			if len(claim.hashes) > 0 {
				if n := s.writeBlockGetData(w, bs, lane, claim); n > 0 {
					return n
				}
			}
		}
	}
	if n := s.forceContiguousHoleGetData(w, bs, lane); n > 0 {
		return n
	}
	// Planner and the single-height hole write both declined. btcd still walks
	// every missing height and skips only live requestedBlocks.
	return s.fetchMissingHeaderBlocksOnPeer(bs, w, lane, peerKnown)
}

func (s *progressiveRawState) setLanePeerHeight(lane int, h int64) {
	if s == nil || lane < 0 || h <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lanePeerKnown == nil {
		s.lanePeerKnown = make(map[int]int64)
	}
	s.lanePeerKnown[lane] = h
}

func (s *progressiveRawState) lanePeerHeight(lane int) int64 {
	if s == nil || lane < 0 {
		return -1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lanePeerKnown == nil {
		return -1
	}
	if h := s.lanePeerKnown[lane]; h > 0 {
		return h
	}
	return -1
}

// releaseLaneHeightsAbove drops this lane's claims past the peer's best height
// so a short peer cannot keep contiguous+1 reserved.
func (s *progressiveRawState) releaseLaneHeightsAbove(lane int, peerKnown int64) int {
	if s == nil || lane < 0 || peerKnown <= 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, l := range s.inFlightLane {
		if l != lane || h <= peerKnown {
			continue
		}
		s.clearInFlightHeightLocked(h)
		n++
	}
	return n
}

// trimClaimAbovePeer keeps only heights this peer has and releases the rest.
func (s *progressiveRawState) trimClaimAbovePeer(claim rawBatchClaim, peerKnown int64) rawBatchClaim {
	if s == nil || peerKnown <= 0 || len(claim.heights) == 0 {
		return claim
	}
	var keepH []int64
	var keepHash [][32]byte
	var drop []int64
	for i, h := range claim.heights {
		if i < len(claim.hashes) && h <= peerKnown {
			keepH = append(keepH, h)
			keepHash = append(keepHash, claim.hashes[i])
			continue
		}
		drop = append(drop, h)
	}
	if len(drop) > 0 {
		s.releaseClaimHeights(drop)
	}
	claim.heights = keepH
	claim.hashes = keepHash
	if len(keepH) > 0 {
		claim.lo = keepH[0]
		claim.hi = keepH[len(keepH)-1]
	}
	return claim
}

func sendBlockGetData(w *MsgWriter, claim rawBatchClaim) error {
	if w == nil || len(claim.hashes) == 0 {
		return fmt.Errorf("no getdata")
	}
	entries := make([]wire.InvEntry, len(claim.hashes))
	for i, h := range claim.hashes {
		entries[i] = wire.InvEntry{Type: wire.InvTypeBlock, Hash: h}
	}
	pl, err := wire.EncodeGetData(entries)
	if err != nil {
		return err
	}
	if err := w.WriteTimeout("getdata", pl, ibdGetDataWriteTimeout); err != nil {
		applog.Line("block", fmt.Sprintf("getdata %s %d..%d write failed: %v", w.PeerAddr, claim.lo, claim.hi, err))
		return err
	}
	if shouldLogBlockGetData() {
		applog.Line("block", fmt.Sprintf("getdata %s %d..%d (%d block(s))", w.PeerAddr, claim.lo, claim.hi, len(claim.hashes)))
	}
	return nil
}

func shouldLogBlockGetData() bool {
	now := time.Now()
	getdataLogMu.Lock()
	defer getdataLogMu.Unlock()
	if now.Sub(getdataLogAt) < 2*time.Second {
		return false
	}
	getdataLogAt = now
	return true
}

var (
	getdataLogMu sync.Mutex
	getdataLogAt time.Time
)

func (s *progressiveRawState) writeBlockGetData(w *MsgWriter, bs *BlockStoreCtx, lane int, claim rawBatchClaim) int {
	_ = bs
	if err := sendBlockGetData(w, claim); err != nil {
		s.releaseClaimHeights(claim.heights)
		return 0
	}
	s.noteLanePeer(lane, w.PeerAddr)
	NoteBlockGetdata(claim.lo, claim.hi, lane)
	return len(claim.hashes)
}

// forceContiguousHoleGetData asks one peer for contiguous+1 when the normal claim
// window came back empty (live: hole 6385302 free, ahead claims gone, no getdata).
func (s *progressiveRawState) forceContiguousHoleGetData(w *MsgWriter, bs *BlockStoreCtx, lane int) int {
	if s == nil || w == nil || bs == nil || bs.Journal == nil || bs.Raw == nil {
		return 0
	}
	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	if cont < 0 {
		hole = 0
	}
	if bs.stagedHoleBlocksFetch(hole) {
		return 0
	}
	hash, err := bs.Journal.HashAt(hole)
	if err != nil {
		return 0
	}
	if bs.Raw.HasStoredBody(hash, store.MinRawBlockBytes(bs.chainNet(), hole)) {
		bs.extendContiguousIfNextStored()
		return 0
	}
	s.mu.Lock()
	if s.inFlight == nil {
		s.inFlight = make(map[int64][32]byte)
	}
	if s.inFlightLane == nil {
		s.inFlightLane = make(map[int64]int)
	}
	if s.inFlightAt == nil {
		s.inFlightAt = make(map[int64]time.Time)
	}
	if at, ok := s.inFlightAt[hole]; ok && time.Since(at) < asyncBodyClaimKeep {
		if _, busy := s.inFlight[hole]; busy {
			s.mu.Unlock()
			return 0
		}
	}
	if _, busy := s.inFlight[hole]; busy {
		s.clearInFlightHeightLocked(hole)
	}
	s.noteInFlightLocked(hole, hash, lane)
	s.idleFull = false
	s.mu.Unlock()
	claim := rawBatchClaim{lo: hole, hi: hole, hashes: [][32]byte{hash}, heights: []int64{hole}}
	return s.writeBlockGetData(w, bs, lane, claim)
}

// requestHoleFromLivePeers sends one hole getdata on the primary or a relay when
// stall recovery sees contiguous+1 free. Writing getdata returns immediately so
// the caller's read loop can store the block.
func (s *progressiveRawState) requestHoleFromLivePeers(bs *BlockStoreCtx, primary *MsgWriter, pm *PeerMgr) int {
	if s == nil || bs == nil || !BodiesBehindHeaders(bs) {
		return 0
	}
	if nearTipBodies(bs) {
		return s.raceNextBodies(bs, pm, primary)
	}
	// Do not return on a stale claim. requestBodiesOnPeer expires it and sends.
	var writers []*MsgWriter
	if primary != nil {
		writers = append(writers, primary)
	}
	if pm != nil {
		for _, addr := range pm.RelayAddrsOrdered(4) {
			mw := pm.LinkByAddr(addr)
			if mw == nil {
				continue
			}
			writers = append(writers, mw)
		}
	}
	for _, w := range writers {
		lane := headerAlongsideBodyLane
		if w != nil && w.PeerAddr != "" {
			lane = s.laneForAddr(w.PeerAddr)
		}
		known := int64(-1)
		if pm != nil && w != nil {
			known = pm.PeerKnownHeight(w.PeerAddr)
		}
		if n := s.requestBodiesFromPeer(w, chain.Params{}, bs, lane, known); n > 0 {
			return n
		}
	}
	return 0
}

// headerBlocksPerGetData is how many missing bodies one getdata may ask for.
// Bitcoin Core MAX_BLOCKS_IN_TRANSIT_PER_PEER is 16. btcd's buildBlockRequest
// walks the same gap and skips only hashes still in requestedBlocks.
const headerBlocksPerGetData = 16

// tipBodyRacePeers is how many peers are asked for the same near-tip window.
// Core assigns different blocks to different peers; within a few minutes of the
// tip one quiet socket must not be the only copy of contiguous+1.
const tipBodyRacePeers = 3

// tipBodyRaceQuiet is how long a near-tip getdata may sit before other peers
// are asked for the same block. The in-flight claim stays so a late reply
// still stores. Core's first stall timeout is 2s; a live tip cannot wait that.
// Long enough for one 16-block reply to land. 200ms started another wave before
// the first peers answered, and every relay poll then fetched the same window.
const tipBodyRaceQuiet = 2 * time.Second

// tipBodyRaceMaxGap is the header lead still treated as tip chase. Larger gaps
// keep per-peer windows so deep IBD does not download the same blocks three times.
const tipBodyRaceMaxGap = 256

// dropAbandonedInFlight clears claims whose lane has no live read and whose
// request time is missing or older than holeInFlightTimeout.
func (s *progressiveRawState) dropAbandonedInFlight() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var drop []int64
	for h := range s.inFlight {
		if s.frontierClaimAbandonedLocked(h) {
			drop = append(drop, h)
		}
	}
	for h := range s.inFlightLane {
		if _, ok := s.inFlight[h]; ok {
			continue
		}
		delete(s.inFlightLane, h)
		delete(s.inFlightAt, h)
		drop = append(drop, h)
	}
	// A lane whose every claim just aged out is not in a live read. Cancel it so
	// the socket returns to the message loop and can accept the next getdata.
	if s.activeBatch != nil && s.inFlightLane != nil {
		lanes := map[int]struct{}{}
		for _, h := range drop {
			if lane, ok := s.inFlightLane[h]; ok {
				lanes[lane] = struct{}{}
			}
		}
		for lane := range lanes {
			live := false
			for h, l := range s.inFlightLane {
				if l != lane {
					continue
				}
				if _, still := s.inFlight[h]; !still {
					continue
				}
				aged := true
				for _, d := range drop {
					if d == h {
						aged = false
						break
					}
				}
				if aged {
					live = true
					break
				}
			}
			if live {
				continue
			}
			if slot := s.activeBatch[lane]; slot != nil && slot.cancel != nil {
				slot.cancel()
				delete(s.activeBatch, lane)
			}
		}
	}
	for _, h := range drop {
		s.clearInFlightHeightLocked(h)
	}
	return len(drop)
}

const (
	connectGapRefetchWait = 8 * time.Second
	connectGapRefetchMax  = 128
	connectGapRefetchScan = 256
	// connectGapNearTipWindow / connectGapNearTipRace: within this many blocks
	// of the header tip an unanswered gap getdata is re-asked from another peer
	// after connectGapNearTipRace instead of asyncBodyClaimKeep.
	connectGapNearTipWindow = 32
	connectGapNearTipRace   = 6 * time.Second
)

// connectGapSkipLog throttles "why we did not ask" lines so a stuck gap is
// diagnosable without drowning the log the way connect miss used to.
var connectGapSkipLog struct {
	mu   sync.Mutex
	need int64
	why  string
	at   time.Time
}

func logConnectGapSkip(need int64, why string) {
	now := time.Now()
	connectGapSkipLog.mu.Lock()
	defer connectGapSkipLog.mu.Unlock()
	if need == connectGapSkipLog.need && why == connectGapSkipLog.why && now.Sub(connectGapSkipLog.at) < 30*time.Second {
		return
	}
	connectGapSkipLog.need = need
	connectGapSkipLog.why = why
	connectGapSkipLog.at = now
	applog.Line("block", fmt.Sprintf("connect gap: waiting on height %d (%s)", need, why))
}

// fetchConnectGapBelowCoverage asks one peer for bodies that connect cannot load
// even though the coverage tip is already past them. Forward IBD keeps fetching
// the header tip in that state, so the missing block is never requested.
//
// Disk-pressure pause must not block this path: a single missing body under a soft
// contiguous tip freezes chainActive, wallet catch-up, and RPC-visible progress,
// while tip getdata can still fill the last few GB of disk. Hole getdata for the
// connect frontier stays up the same way RAM hard pressure keeps hole getdata up.
func (s *progressiveRawState) fetchConnectGapBelowCoverage(bs *BlockStoreCtx, primary *MsgWriter, pm *PeerMgr) int {
	if s == nil || bs == nil || bs.Journal == nil || bs.Raw == nil {
		return 0
	}
	gap := ConnectBodyGapHeight(bs)
	if gap < 0 {
		s.clearConnectGapKeep()
		return 0
	}
	cont := bs.ContiguousRawHeight()
	// The next missing body is contiguous+1. Skipping whenever the cursor was
	// still below that height meant nobody requested it, and the cursor only
	// moved on the 45s stall timer. Holes under a soft-seeded cursor (gap <= cont)
	// still use this path.
	if cont >= 0 && gap > cont+1 {
		return 0
	}
	s.mu.Lock()
	same := s.connectGapSet && s.connectGapNeed == gap && time.Since(s.connectGapAsked) < connectGapRefetchWait
	s.mu.Unlock()
	if same {
		return 0
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < gap {
		return 0
	}
	scanHi := gap + connectGapRefetchScan - 1
	if scanHi > tip {
		scanHi = tip
	}
	var heights []int64
	var hashes [][32]byte
	for h := gap; h <= scanHi && len(heights) < connectGapRefetchMax; h++ {
		hash, herr := bs.Journal.HashAt(h)
		if herr != nil {
			break
		}
		if bs.Raw.HasStoredBody(hash, store.MinRawBlockBytes(bs.chainNet(), h)) {
			if len(heights) > 0 {
				break
			}
			continue
		}
		heights = append(heights, h)
		hashes = append(hashes, hash)
	}
	if len(heights) == 0 {
		// Re-check: another goroutine may have stored the body since ConnectBodyGapHeight.
		if ConnectBodyGapHeight(bs) < 0 {
			return 0
		}
		hash, herr := bs.Journal.HashAt(gap)
		if herr != nil {
			logConnectGapSkip(gap, "hash at gap unavailable")
			return 0
		}
		// HasStoredBody can disagree with Get after a torn locator. Drop the
		// unreadable entry so getdata can replace it; do not remove a body that
		// just arrived (ConnectBodyGapHeight already re-checked above).
		if bs.Raw.HasStoredBody(hash, store.MinRawBlockBytes(bs.chainNet(), gap)) {
			_ = bs.Raw.Remove(hash)
		}
		heights = []int64{gap}
		hashes = [][32]byte{hash}
	}
	// Prefer peers whose remembered tip covers the gap. Do not refuse everyone
	// when all look short: handshake nStartingHeight is often another DogeGo
	// advertising chainActive (~6.2M) or a local peer mid-sync (~4.6M), and
	// excluding them left connect stuck with "no peer tall enough" while the
	// bodies those peers already store would unblock chainActive.
	// Near the header tip a block that has not arrived after a few seconds is
	// late, not slow: Core races tip blocks across peers. Holding the claim for
	// asyncBodyClaimKeep left chainActive minutes behind the header tip.
	nearTip := tip-gap <= connectGapNearTipWindow
	keepFor := asyncBodyClaimKeep
	s.mu.Lock()
	lastPeer := s.connectGapPeer
	s.mu.Unlock()
	if nearTip {
		keepFor = connectGapNearTipRace
	}
	var w, short, sameAsLast *MsgWriter
	for _, cand := range bodyRaceWriters(pm, primary, gap) {
		if cand == nil {
			continue
		}
		if nearTip && lastPeer != "" && cand.PeerAddr == lastPeer {
			if sameAsLast == nil {
				sameAsLast = cand
			}
			continue
		}
		known := int64(-1)
		if pm != nil && cand.PeerAddr != "" {
			known = pm.PeerKnownHeight(cand.PeerAddr)
		}
		if known > 0 && known < gap {
			if short == nil {
				short = cand
			}
			continue
		}
		w = cand
		break
	}
	if w == nil {
		w = short
	}
	if w == nil {
		w = sameAsLast
	}
	if w == nil {
		logConnectGapSkip(gap, "no connected peer for connect gap getdata")
		return 0
	}
	lane := headerAlongsideBodyLane
	s.mu.Lock()
	s.connectGapAsked = time.Now()
	s.connectGapNeed = gap
	s.connectGapSet = true
	s.connectGapPeer = w.PeerAddr
	s.connectGapKeep = make(map[int64]struct{}, len(heights))
	keptH := heights[:0]
	keptHash := hashes[:0]
	for i, h := range heights {
		s.connectGapKeep[h] = struct{}{}
		if at, taken := s.inFlightAt[h]; taken {
			if _, live := s.inFlight[h]; live && time.Since(at) < keepFor {
				continue
			}
			s.clearInFlightHeightLocked(h)
		}
		s.noteInFlightLocked(h, hashes[i], lane)
		keptH = append(keptH, h)
		keptHash = append(keptHash, hashes[i])
	}
	heights = keptH
	hashes = keptHash
	s.mu.Unlock()
	if len(heights) == 0 {
		logConnectGapSkip(gap, "gap heights already in-flight")
		return 0
	}
	claim := rawBatchClaim{lo: heights[0], hi: heights[len(heights)-1], hashes: hashes, heights: heights}
	n := s.writeBlockGetData(w, bs, lane, claim)
	if n == 0 {
		s.mu.Lock()
		for _, h := range claim.heights {
			delete(s.connectGapKeep, h)
			s.clearInFlightHeightLocked(h)
		}
		s.mu.Unlock()
		logConnectGapSkip(gap, "getdata write failed")
		return 0
	}
	applog.Line("block", fmt.Sprintf("connect gap: getdata %s %d..%d (%d block(s) below coverage %d)", w.PeerAddr, claim.lo, claim.hi, n, cont))
	return n
}

func (s *progressiveRawState) clearConnectGapKeep() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connectGapSet && len(s.connectGapKeep) == 0 {
		return
	}
	for h := range s.connectGapKeep {
		s.clearInFlightHeightLocked(h)
	}
	s.connectGapKeep = nil
	s.connectGapSet = false
}

// fetchMissingHeaderBlocks sends getdata for the next missing bodies.
// Near the tip the same window goes to several peers. Farther back, each peer
// takes the next free 16-block slice (Core FindNextBlocksToDownload).
func (s *progressiveRawState) fetchMissingHeaderBlocks(bs *BlockStoreCtx, primary *MsgWriter, pm *PeerMgr) int {
	if s == nil || bs == nil || !BodiesBehindHeaders(bs) {
		return 0
	}
	if nearTipBodies(bs) {
		return s.raceNextBodies(bs, pm, primary)
	}
	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	if cont < 0 {
		hole = 0
	}
	writers := bodyRaceWriters(pm, primary, hole)
	if len(writers) == 0 {
		if n := s.dropAbandonedInFlight(); n > 0 {
			applog.Line("block", fmt.Sprintf("released %d abandoned in-flight block claim(s)", n))
		}
		return 0
	}
	for _, w := range writers {
		lane := headerAlongsideBodyLane
		if w.PeerAddr != "" {
			if id := s.laneForAddr(w.PeerAddr); id > 0 {
				lane = id
			}
		}
		known := int64(-1)
		if pm != nil && w.PeerAddr != "" {
			known = pm.PeerKnownHeight(w.PeerAddr)
		}
		if n := s.fetchMissingHeaderBlocksOnPeer(bs, w, lane, known); n > 0 {
			return n
		}
	}
	return 0
}

// fetchMissingHeaderBlocksOnPeer is btcd buildBlockRequest for one peer: walk
// from contiguous+1 toward the header tip, skip live claims, and write one
// getdata of up to headerBlocksPerGetData blocks.
func (s *progressiveRawState) fetchMissingHeaderBlocksOnPeer(bs *BlockStoreCtx, w *MsgWriter, lane int, peerKnown int64) int {
	if s == nil || w == nil || bs == nil || bs.Journal == nil || !BodiesBehindHeaders(bs) {
		return 0
	}
	if n := s.dropAbandonedInFlight(); n > 0 {
		applog.Line("block", fmt.Sprintf("released %d abandoned in-flight block claim(s)", n))
	}
	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	if cont < 0 {
		hole = 0
	}
	if peerKnown > 0 && hole > peerKnown {
		return 0
	}
	nWant := headerBlocksPerGetData
	deepIBD := !nearTipBodies(bs)
	if deepIBD {
		nWant = ibdGetDataBatch
	}
	// Always honor the lane budget. The old check only stopped when this lane
	// still held the hole, so a staged or expired hole let the same peer add
	// another 128 heights on every pump (live: one address at 2064, budget 256).
	budget := s.shedExcessLaneInFlight(bs, lane)
	if budget < 1 {
		budget = progressiveBatchSize
	}
	held := s.laneInFlightCount(lane)
	if held >= budget {
		return 0
	}
	if room := budget - held; nWant > room {
		nWant = room
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < hole {
		return 0
	}
	// Deep IBD walks the full MemeBlocks ahead window so many assist peers can
	// claim distinct ranges. The old nWant*4 (~512) scan filled with in-flight
	// hole claims and left every other peer with nothing to ask.
	scanHi := hole + int64(nWant*4) - 1
	if deepIBD {
		scanHi = hole + int64(maxIBDFetchWindow) - 1
	}
	if scanHi > tip {
		scanHi = tip
	}
	if peerKnown > 0 && scanHi > peerKnown {
		scanHi = peerKnown
	}
	s.mu.Lock()
	busy := make(map[int64]struct{}, len(s.inFlight))
	for h := range s.inFlight {
		if h >= hole && h <= scanHi {
			busy[h] = struct{}{}
		}
	}
	s.mu.Unlock()
	var heights []int64
	var hashes [][32]byte
	for h := hole; h <= scanHi && len(heights) < nWant; h++ {
		if _, taken := busy[h]; taken {
			continue
		}
		if h == hole && bs.stagedHoleBlocksFetch(h) {
			continue
		}
		// Ahead bodies already in the RAM stage must not be re-requested; the
		// drain loop will write them once the hole advances.
		if h != hole && bs.DownloadStageHas(h) {
			continue
		}
		hash, err := bs.Journal.HashAt(h)
		if err != nil {
			break
		}
		if h == hole && bs.Raw != nil && bs.Raw.HasStoredBody(hash, store.MinRawBlockBytes(bs.chainNet(), h)) {
			before := bs.ContiguousRawHeight()
			bs.extendContiguousIfNextStored()
			if bs.ContiguousRawHeight() != before {
				continue
			}
		}
		heights = append(heights, h)
		hashes = append(hashes, hash)
	}
	if len(heights) == 0 {
		return 0
	}
	if lane < 0 {
		lane = headerAlongsideBodyLane
	}
	s.mu.Lock()
	keptH := heights[:0]
	keptHash := hashes[:0]
	for i, h := range heights {
		if _, taken := s.inFlight[h]; taken {
			continue
		}
		s.noteInFlightLocked(h, hashes[i], lane)
		keptH = append(keptH, h)
		keptHash = append(keptHash, hashes[i])
	}
	heights = keptH
	hashes = keptHash
	if len(heights) > 0 {
		s.idleFull = false
	}
	s.mu.Unlock()
	if len(heights) == 0 {
		return 0
	}
	claim := rawBatchClaim{lo: heights[0], hi: heights[len(heights)-1], hashes: hashes, heights: heights}
	n := s.writeBlockGetData(w, bs, lane, claim)
	if n == 0 {
		s.releaseClaimHeights(heights)
	}
	return n
}

// nearTipBodies is true when the header lead is small enough that one quiet
// peer must not be the only copy of the next blocks.
func nearTipBodies(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || !BodiesBehindHeaders(bs) {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	if cont < 0 {
		hole = 0
	}
	if tip < hole {
		return false
	}
	return tip-hole < tipBodyRaceMaxGap
}

// askHoleFromHeaderPeer writes getdata for contiguous+1 on the socket that just
// delivered that header. Core asks the same peer immediately; waiting for a
// different outbound (or skipping because another lane claimed the hole) is
// how bodies sat seconds to minutes behind a live header tip.
func (s *progressiveRawState) askHoleFromHeaderPeer(bs *BlockStoreCtx, w *MsgWriter, lane int, peerKnown int64) int {
	if s == nil || w == nil || bs == nil || bs.Journal == nil || !BodiesBehindHeaders(bs) {
		return 0
	}
	if lane < 0 {
		lane = headerAlongsideBodyLane
		if w.PeerAddr != "" {
			if id := s.laneForAddr(w.PeerAddr); id > 0 {
				lane = id
			}
		}
	}
	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	if cont < 0 {
		hole = 0
	}
	if peerKnown > 0 && hole > peerKnown {
		return 0
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < hole {
		return 0
	}
	var heights []int64
	var hashes [][32]byte
	maxH := hole + headerBlocksPerGetData - 1
	if maxH > tip {
		maxH = tip
	}
	if peerKnown > 0 && maxH > peerKnown {
		maxH = peerKnown
	}
	for h := hole; h <= maxH && len(heights) < headerBlocksPerGetData; h++ {
		if bs.ContiguousRawHeight() >= h {
			continue
		}
		hash, err := bs.Journal.HashAt(h)
		if err != nil {
			break
		}
		if bs.Raw != nil && bs.Raw.HasStoredBody(hash, store.MinRawBlockBytes(bs.chainNet(), h)) {
			bs.extendContiguousIfNextStored()
			if bs.ContiguousRawHeight() >= h {
				continue
			}
		}
		heights = append(heights, h)
		hashes = append(hashes, hash)
	}
	if len(heights) == 0 {
		return 0
	}
	s.mu.Lock()
	for i, h := range heights {
		s.noteInFlightLocked(h, hashes[i], lane)
	}
	s.idleFull = false
	s.mu.Unlock()
	claim := rawBatchClaim{lo: heights[0], hi: heights[len(heights)-1], hashes: hashes, heights: heights}
	n := s.writeBlockGetData(w, bs, lane, claim)
	if n == 0 {
		s.releaseClaimHeights(heights)
	}
	return n
}

// askBodiesNow writes getdata and returns. The header peer is asked first.
// Farther back it asks this peer for the next free slice. peerKnown -1 means
// the caller does not know the height and must not reuse a stale lane memory.
func (s *progressiveRawState) askBodiesNow(bs *BlockStoreCtx, pm *PeerMgr, w *MsgWriter, lane int, peerKnown int64) int {
	if s == nil || bs == nil {
		return 0
	}
	if !BodiesBehindHeaders(bs) {
		s.mu.Lock()
		s.idleFull = true
		s.mu.Unlock()
		return 0
	}
	if nearTipBodies(bs) {
		// Near tip: race a small window across peers. Do not fall through to a
		// second getdata on every relay/assist poll (duplicate deliveries stall tip).
		return s.raceNextBodies(bs, pm, w)
	}
	if w == nil {
		return 0
	}
	if lane < 0 {
		lane = headerAlongsideBodyLane
		if w.PeerAddr != "" {
			if id := s.laneForAddr(w.PeerAddr); id > 0 {
				lane = id
			}
		}
	}
	// Deep IBD: each peer claims the next free slice of the fat ahead window.
	// askHoleFromHeaderPeer used to run first and pile every assist lane onto the
	// same 16 hole heights, so the 4096-wide pipe never filled and ingest sat
	// around ~1-2 blk/s with hundreds of "in flight" claims stuck on the hole.
	return s.fetchMissingHeaderBlocksOnPeer(bs, w, lane, peerKnown)
}

func rankPeerHeight(h, hole int64) int64 {
	if h > 0 && h >= hole {
		return h + 1_000_000_000
	}
	if h < 0 {
		return 500_000_000
	}
	return h
}

// bodyRaceWriters orders connected peers by who is most likely to have the
// next block. A peer whose remembered height is below the hole is last, not
// excluded: that height is often a stale handshake after we already passed it,
// and refusing every peer is how getdata stopped while headers kept moving.
func bodyRaceWriters(pm *PeerMgr, prefer *MsgWriter, hole int64) []*MsgWriter {
	pm = currentLivePeerMgr(pm)
	type cand struct {
		w *MsgWriter
		h int64
	}
	var all []cand
	add := func(w *MsgWriter) {
		if w == nil {
			return
		}
		for _, c := range all {
			if c.w == w || (w.PeerAddr != "" && c.w.PeerAddr == w.PeerAddr) {
				return
			}
		}
		h := int64(-1)
		if pm != nil && w.PeerAddr != "" {
			h = pm.PeerKnownHeight(w.PeerAddr)
		}
		all = append(all, cand{w: w, h: h})
	}
	add(prefer)
	if pm != nil {
		add(pm.PrimaryWriter())
		for _, addr := range pm.RelayAddrsOrdered(8) {
			add(pm.LinkByAddr(addr))
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		return rankPeerHeight(all[i].h, hole) > rankPeerHeight(all[j].h, hole)
	})
	out := make([]*MsgWriter, 0, len(all))
	for i := range all {
		out = append(out, all[i].w)
	}
	return out
}

// tipBodyRaceRetry is how long a peer keeps its claim on the hole before the race
// moves on to peers that have not been asked yet. A socket that has not answered
// getdata for one block in this long is treated as quiet for this hole.
const tipBodyRaceRetry = 1500 * time.Millisecond

// pickTipRaceWriters chooses up to tipBodyRacePeers sockets for this hole, rotating
// away from peers already asked within tipBodyRaceRetry. Once every candidate has
// been asked, the longest-waiting ones are asked again (they may just be slow), so
// getdata never stops while any peer is connected. Caller holds s.tipRaceMu.
func (s *progressiveRawState) pickTipRaceWriters(hole int64, ranked []*MsgWriter, now time.Time) []*MsgWriter {
	if s.tipRaceHole != hole || s.tipRaceAsked == nil {
		s.tipRaceHole = hole
		s.tipRaceAsked = make(map[string]time.Time, len(ranked))
	}
	key := func(w *MsgWriter) string {
		if w.PeerAddr != "" {
			return w.PeerAddr
		}
		return fmt.Sprintf("%p", w)
	}
	var fresh, stale []*MsgWriter
	for _, w := range ranked {
		if w == nil {
			continue
		}
		at, asked := s.tipRaceAsked[key(w)]
		switch {
		case !asked:
			fresh = append(fresh, w)
		case now.Sub(at) >= tipBodyRaceRetry:
			stale = append(stale, w)
		}
	}
	// Oldest ask first among the stale ones.
	sort.SliceStable(stale, func(i, j int) bool {
		return s.tipRaceAsked[key(stale[i])].Before(s.tipRaceAsked[key(stale[j])])
	})
	out := make([]*MsgWriter, 0, tipBodyRacePeers)
	for _, w := range append(fresh, stale...) {
		if len(out) >= tipBodyRacePeers {
			break
		}
		out = append(out, w)
	}
	for _, w := range out {
		s.tipRaceAsked[key(w)] = now
	}
	if len(out) > 0 {
		s.tipRaceLastAsk = now
	}
	return out
}

// tipBodyRaceWave spaces successive getdata waves for one hole.
const tipBodyRaceWave = 500 * time.Millisecond

func (s *progressiveRawState) touchInFlightFrom(lo int64) {
	if s == nil || lo < 0 {
		return
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	hi := lo + headerBlocksPerGetData
	for h := range s.inFlight {
		if h >= lo && h < hi {
			if s.inFlightAt == nil {
				s.inFlightAt = make(map[int64]time.Time)
			}
			s.inFlightAt[h] = now
			// Expiry reads the lease. Touching only inFlightAt let claims a
			// peer was still delivering time out and be fetched again.
			if lease := s.bodyLeases[h]; lease != nil {
				lease.claimedAt = now
				lease.deadline = now.Add(aheadInFlightTimeout)
			}
		}
	}
}

func (s *progressiveRawState) holeClaimAge(hole int64) (busy bool, age time.Duration) {
	if s == nil || hole < 0 {
		return false, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.inFlight[hole]; !ok {
		return false, 0
	}
	at, ok := s.inFlightAt[hole]
	if !ok || at.IsZero() {
		return true, tipBodyRaceQuiet
	}
	return true, time.Since(at)
}

func (s *progressiveRawState) clearInFlightRange(lo, hi int64) {
	if s == nil || hi < lo {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for h := lo; h <= hi; h++ {
		if _, ok := s.inFlight[h]; ok {
			s.clearInFlightHeightLocked(h)
		}
	}
}

// raceNextBodies asks several peers for the same next-body window. btcd keeps
// requestedBlocks on one sync peer and switches when that peer stalls. Core
// spreads the window across peers and reassigns after BLOCK_STALLING_TIMEOUT.
// One in-flight map entry used to make every other peer return 0, including
// after the claim was abandoned because the remembered height was below the hole.
func (s *progressiveRawState) raceNextBodies(bs *BlockStoreCtx, pm *PeerMgr, prefer *MsgWriter) int {
	if s == nil || bs == nil || bs.Journal == nil || !nearTipBodies(bs) {
		return 0
	}
	s.mu.Lock()
	paused := s.diskPressurePaused
	s.mu.Unlock()
	if paused {
		return 0
	}
	s.tipRaceMu.Lock()
	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	if cont < 0 {
		hole = 0
	}
	if n := s.dropAbandonedInFlight(); n > 0 {
		applog.Line("block", fmt.Sprintf("released %d abandoned in-flight block claim(s)", n))
	}
	// A fresh claim stays so a late block still stores. After tipBodyRaceQuiet,
	// ask the rest of the mesh without dropping that claim.
	if busy, age := s.holeClaimAge(hole); busy && age < tipBodyRaceQuiet {
		s.tipRaceMu.Unlock()
		return 0
	}
	// Later waves for the same hole go out every tipBodyRaceWave, each to peers
	// not asked yet (see pickTipRaceWriters), unless the header peer itself is asking.
	if prefer == nil && s.tipRaceHole == hole && !s.tipRaceLastAsk.IsZero() && time.Since(s.tipRaceLastAsk) < tipBodyRaceWave {
		s.tipRaceMu.Unlock()
		return 0
	}
	hiLimit := hole + headerBlocksPerGetData - 1
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < hole {
		s.tipRaceMu.Unlock()
		return 0
	}
	if hiLimit > tip {
		hiLimit = tip
	}
	var heights []int64
	var hashes [][32]byte
	for h := hole; h <= hiLimit && len(heights) < headerBlocksPerGetData; h++ {
		if bs.ContiguousRawHeight() >= h {
			continue
		}
		if h == hole && bs.stagedHoleBlocksFetch(h) {
			continue
		}
		hash, herr := bs.Journal.HashAt(h)
		if herr != nil {
			break
		}
		if h == hole && bs.Raw != nil && bs.Raw.HasStoredBody(hash, store.MinRawBlockBytes(bs.chainNet(), h)) {
			before := bs.ContiguousRawHeight()
			bs.extendContiguousIfNextStored()
			if bs.ContiguousRawHeight() != before {
				continue
			}
		}
		heights = append(heights, h)
		hashes = append(hashes, hash)
	}
	if len(heights) == 0 {
		s.tipRaceMu.Unlock()
		return 0
	}
	ranked := bodyRaceWriters(pm, prefer, hole)
	if len(ranked) == 0 {
		s.tipRaceMu.Unlock()
		return 0
	}
	now := time.Now()
	writers := s.pickTipRaceWriters(hole, ranked, now)
	// The socket that just delivered the header is always asked (Core asks the
	// announcing peer first) even when it was tried for this hole a moment ago.
	if prefer != nil {
		found := false
		for _, w := range writers {
			if w == prefer {
				found = true
				break
			}
		}
		if !found {
			writers = append([]*MsgWriter{prefer}, writers...)
		}
	}
	if len(writers) == 0 {
		s.tipRaceMu.Unlock()
		return 0
	}
	s.mu.Lock()
	for i, h := range heights {
		s.noteInFlightLocked(h, hashes[i], headerAlongsideBodyLane)
	}
	s.idleFull = false
	s.mu.Unlock()
	claim := rawBatchClaim{lo: heights[0], hi: heights[len(heights)-1], hashes: hashes, heights: heights}
	s.tipRaceMu.Unlock()

	sent := 0
	ask := func(w *MsgWriter) {
		if w == nil {
			return
		}
		if err := sendBlockGetData(w, claim); err != nil {
			return
		}
		s.noteLanePeer(headerAlongsideBodyLane, w.PeerAddr)
		sent++
	}
	for _, w := range writers {
		ask(w)
	}
	if sent == 0 {
		s.releaseClaimHeights(heights)
		return 0
	}
	NoteBlockGetdata(claim.lo, claim.hi, headerAlongsideBodyLane)
	if sent > 1 {
		applog.Line("block", fmt.Sprintf("tip-race getdata %d..%d on %d peer(s)", claim.lo, claim.hi, sent))
	}
	return len(heights)
}

// releaseNotFoundBlocks drops getdata claims a peer answered with notfound.
// btcd deletes those hashes from requestedBlocks so the next walk can ask again.
func (s *progressiveRawState) releaseNotFoundBlocks(payload []byte) int {
	if s == nil || len(payload) == 0 {
		return 0
	}
	entries, err := wire.DecodeInvPayload(payload)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.Type != wire.InvTypeBlock && e.Type != wire.InvTypeWitnessBlock {
			continue
		}
		h := s.heightForInFlightHash(e.Hash)
		if h < 0 {
			continue
		}
		s.releaseInFlightHeight(h)
		n++
	}
	if n > 0 {
		applog.Line("block", fmt.Sprintf("notfound released %d in-flight block claim(s)", n))
	}
	return n
}

// pickBodyDownloadPeer chooses a connected peer whose best-known height covers
// the next body. Peers still below that height are not asked. An unknown
// height is allowed, matching btcd when LastBlock has not been learned yet.
func pickBodyDownloadPeer(primary *MsgWriter, pm *PeerMgr, hole int64) *MsgWriter {
	var best *MsgWriter
	bestH := int64(-1)
	consider := func(w *MsgWriter) {
		if w == nil {
			return
		}
		h := int64(-1)
		if pm != nil && w.PeerAddr != "" {
			h = pm.PeerKnownHeight(w.PeerAddr)
		}
		if h > 0 && hole >= 0 && h < hole {
			return
		}
		if best == nil || h > bestH {
			best = w
			bestH = h
		}
	}
	consider(primary)
	if pm != nil {
		for _, addr := range pm.RelayAddrsOrdered(8) {
			consider(pm.LinkByAddr(addr))
		}
	}
	return best
}

// acceptHeaderPeerBlock stores a block reply on the headers TCP session and refills getdata.
func (s *progressiveRawState) acceptHeaderPeerBlock(w *MsgWriter, p chain.Params, bs *BlockStoreCtx, payload []byte) bool {
	if s == nil || bs == nil || len(payload) < 80 {
		return false
	}
	got := pow.BlockHashLE(payload[:80])
	height := s.heightForLaneHash(headerAlongsideBodyLane, got)
	if height < 0 {
		return false
	}
	if _, ok := storeInboundBlockBody(bs, payload, height); ok {
		s.releaseInFlightHeight(height)
		s.touchInFlightFrom(height + 1)
		s.requestBodiesAlongsideHeaders(w, p, bs, -1)
		return true
	}
	s.releaseInFlightHeight(height)
	return false
}

func (s *progressiveRawState) laneInFlightCount(lane int) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, l := range s.inFlightLane {
		if l == lane {
			if _, ok := s.inFlight[h]; ok {
				n++
			}
		}
	}
	return n
}

func (s *progressiveRawState) heightForLaneHash(lane int, hash [32]byte) int64 {
	if s == nil {
		return -1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for h, got := range s.inFlight {
		if got == hash && s.inFlightLane[h] == lane {
			return h
		}
	}
	return -1
}

func (s *progressiveRawState) releaseClaimHeights(heights []int64) {
	for _, h := range heights {
		s.releaseInFlightHeight(h)
	}
}

func (s *progressiveRawState) releaseStaleLaneInFlight(lane int, maxAge time.Duration) int {
	if s == nil || lane < 0 || maxAge <= 0 {
		return 0
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, l := range s.inFlightLane {
		if l != lane {
			continue
		}
		at, ok := s.inFlightAt[h]
		if !ok || now.Sub(at) < maxAge {
			continue
		}
		s.clearInFlightHeightLocked(h)
		n++
	}
	return n
}

func (s *progressiveRawState) heightForInFlightHash(hash [32]byte) int64 {
	if s == nil {
		return -1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureBodyLeasesLocked()
	for h, lease := range s.bodyLeases {
		if lease != nil && lease.hash == hash {
			return h
		}
	}
	return -1
}

// acceptBelowCoverageBlock stores a getdata reply for a body connect cannot load
// under the coverage tip. Tip blocks stay on the broadcast path so they still connect.
func (s *progressiveRawState) acceptBelowCoverageBlock(w *MsgWriter, p chain.Params, bs *BlockStoreCtx, payload []byte) bool {
	if s == nil || bs == nil || len(payload) < 80 {
		return false
	}
	if BodiesBehindHeaders(bs) {
		return s.acceptClaimedBlock(w, p, bs, payload)
	}
	got := pow.BlockHashLE(payload[:80])
	height := s.heightForInFlightHash(got)
	if height < 0 {
		return false
	}
	cont := bs.ContiguousRawHeight()
	if cont < 0 || height > cont {
		return false
	}
	return s.acceptClaimedBlock(w, p, bs, payload)
}

// acceptClaimedBlock stores a block that matches any in-flight getdata claim.
// Relay and primary read loops use this during body IBD so a full ConnectBlock
// is not required before the contiguous raw tip can advance.
func (s *progressiveRawState) acceptClaimedBlock(w *MsgWriter, p chain.Params, bs *BlockStoreCtx, payload []byte) bool {
	if s == nil || bs == nil || len(payload) < 80 {
		return false
	}
	got := pow.BlockHashLE(payload[:80])
	height := s.heightForInFlightHash(got)
	if height < 0 {
		return false
	}
	if _, ok := storeInboundBlockBody(bs, payload, height); ok {
		s.releaseInFlightHeight(height)
		// A live download must not look stalled. The rest of this window keeps
		// its claim; only a window with no deliveries is re-asked after 2s.
		s.touchInFlightFrom(height + 1)
		if w != nil {
			lane := headerAlongsideBodyLane
			if w.PeerAddr != "" {
				lane = s.laneForAddr(w.PeerAddr)
			}
			// -1: do not reuse a remembered height below the new hole. That
			// returned 0 after the block was stored and nobody asked again.
			s.askBodiesNow(bs, nil, w, lane, -1)
		}
		return true
	}
	s.releaseInFlightHeight(height)
	return false
}

func (s *progressiveRawState) releaseStaleHeaderPeerInFlight(maxAge time.Duration) int {
	if s == nil || maxAge <= 0 {
		return 0
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, lane := range s.inFlightLane {
		if lane != headerAlongsideBodyLane {
			continue
		}
		at, ok := s.inFlightAt[h]
		if !ok || now.Sub(at) < maxAge {
			continue
		}
		s.clearInFlightHeightLocked(h)
		n++
	}
	return n
}

// ensureBodyDownloadArmed clears stale idleFull while headers still lead stored bodies so claimBatch
// and stall recovery cannot deadlock (idleFull disables both fetch and MaybeRecoverIBDStall).
func (s *progressiveRawState) ensureBodyDownloadArmed(bs *BlockStoreCtx) {
	if s == nil || bs == nil || !BodiesBehindHeaders(bs) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idleFull {
		s.idleFull = false
	}
}

// MaybePumpBodyIBDDownload proactively fetches the next missing bodies on the primary link during
// forward IBD (Core-style continuous download). Returns blocks stored this round.
func MaybePumpBodyIBDDownload(
	ctx context.Context,
	mw *MsgWriter,
	p chain.Params,
	bs *BlockStoreCtx,
	raw *progressiveRawState,
	scorer *BlockPeerScorer,
	book *AddrBook,
	lastPump *time.Time,
) int {
	n, _ := MaybePumpLaneBodyIBDDownload(ctx, mw, p, bs, raw, 0, scorer, book, lastPump)
	return n
}

// MaybePumpLaneBodyIBDDownload runs proactive getdata on any sync lane (primary lane 0 or relay/assist).
// The error is non-nil when the peer stream failed (caller must disconnect; do not issue more getdata).
func MaybePumpLaneBodyIBDDownload(
	ctx context.Context,
	mw *MsgWriter,
	p chain.Params,
	bs *BlockStoreCtx,
	raw *progressiveRawState,
	laneID int,
	scorer *BlockPeerScorer,
	book *AddrBook,
	lastPump *time.Time,
) (int, error) {
	if raw == nil || bs == nil || mw == nil || !raw.bodiesDownloadActive(bs) {
		return 0, nil
	}
	raw.ensureBodyDownloadArmed(bs)
	// Soft-stall hole reclaim: skip the 50ms pump throttle so another lane grabs contiguous+1 ASAP.
	if lastPump != nil && !lastPump.IsZero() && time.Since(*lastPump) < bodyIBDPumpInterval && !raw.HoleReclaimPending() {
		return 0, nil
	}
	if lastPump != nil {
		*lastPump = time.Now()
	}
	_ = ctx
	_ = p
	_ = scorer
	_ = book
	// Write getdata and return. A blocking getdata read ate header replies on
	// this socket (live: headers frozen at 6386413 while peers were 129 ahead).
	n := raw.askBodiesNow(bs, nil, mw, laneID, -1)
	return n, nil
}

// blockAssistSessionsStalled reports assist TCP sessions that outlived recent body storage progress.
func blockAssistSessionsStalled(raw *progressiveRawState, reg *AssistPeerRegistry) bool {
	if raw == nil || reg == nil || reg.Count() == 0 {
		return false
	}
	if raw.hasDownloadInFlight() {
		return false
	}
	snap := raw.snapshot()
	lastUnix, _ := snap["last_block_stored_at"].(int64)
	if lastUnix <= 0 {
		return false
	}
	return time.Since(time.Unix(lastUnix, 0)) >= bodyIBDAssistStallRelaunch
}
