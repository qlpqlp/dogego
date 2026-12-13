// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/store"
)

// heightPeerMissTTL is how long a peer is skipped for a height after notfound/timeout/incomplete.
const heightPeerMissTTL = 2 * time.Minute

// rawBatchClaim is a claimed contiguous run of missing block heights (in flight until finishBatch).
type rawBatchClaim struct {
	heights []int64
	hashes  [][32]byte
	lo, hi  int64
}

// progressiveRawState coordinates forward raw-block download with parallel workers via in-flight claims.
type progressiveRawState struct {
	mu                 sync.Mutex
	chainDir           string
	lastTip            int64
	nextProbe          int64 // scan start for gaps (ascending)
	idleFull           bool
	diskPressurePaused bool      // low datadir free space; claimBatch refuses new body getdata
	ramPressureLevel   int       // 0=ok 1=soft 2=hard (mempressure); throttles peer in-flight only
	hardFlushAt        time.Time // last hard-pressure UTXO working-set flush
	inFlight           map[int64][32]byte
	inFlightLane       map[int64]int       // height → sync lane (0 = primary)
	inFlightAt         map[int64]time.Time // height → claim time (MemeBlocks hole race / timeouts)
	// bodyLeases is the ownership source for requested bodies. The three maps
	// above remain read projections for diagnostics and older call sites.
	bodyLeases  map[int64]*bodyLease
	syncWorkers int // parallel download lanes (primary + block-assist); 1 = no striping

	// Throttles for the O(in-flight) sweeps that claim planning used to run per received block.
	lastInFlightSweepAt time.Time
	lastBelowContSweep  int64
	belowContSwept      bool

	ibdStarted          time.Time
	blocksStoredIBD     int64
	lastStoredAt        time.Time
	lastContigAdvanceAt time.Time       // wall time of the last contiguous tip increase (hole stall clock)
	rateSamples         []ibdRateSample // recent window for stable blk/min (not lifetime mean)

	laneAddr                map[int]string // sync lane → peer host:port (block stall detection)
	lanePeerKnown           map[int]int64  // sync lane → best height that peer has shown (Core best-known block)
	peerLane                map[string]int // peer host:port → unique getdata lane (no hash collisions)
	stallingSince           time.Time      // Core nStallingSince when frontier height is in-flight
	orphanHoleSince         time.Time      // contiguous+1 free while bodies lag headers (ahead-only window)
	orphanHoleFrontier      int64          // frontier height for orphanHoleSince (-1 none)
	orphanHoleReclaims      int            // consecutive reclaims without contiguous advance
	lastOrphanHoleLog       time.Time      // rate-limit identical reclaim lines
	lastUnstickCancelLog    time.Time      // rate-limit "canceled N hung batch" lines
	blockStallingTimeoutCur time.Duration  // Core adaptive BLOCK_STALLING_TIMEOUT (0 → 2s default)
	softStallFrontier       int64          // last stalled frontier awaiting reclaim (-1 none)
	softStallPeer           string         // peer denied from immediately reclaiming the hole
	softStallAt             time.Time      // when softStallPeer was set (TTL)
	softStallCount          int            // retained for RPC/compat; soft-stall path removed
	lastStallPeer           string         // last peer hard-penalized for block stalling (budget floor + RPC)
	lastStallAt             time.Time
	holeReclaimNotify       chan struct{} // closed/recreated to wake assists after stall hole release
	// heightPeerMiss skips a peer for a height after notfound/timeout/incomplete (~2m TTL).
	// Other peers may still claim that height; the same peer may claim other heights.
	heightPeerMiss map[int64]map[string]time.Time
	// ibdIncidents is a ring of height recovery events for Analytics / live diagnostics.
	ibdIncidents     []ibdHeightIncident
	emptyClaimStreak int // consecutive empty claimBatch results (ETA reliability)

	laneDownloadSince       map[int]time.Time // per sync lane: first getdata in current batch
	lastDownloadTimeoutPeer string
	lastDownloadTimeoutAt   time.Time

	laneDelivery         map[int][]laneDeliverySample // recent deliveries for adaptive in-flight budgets
	laneBudgetApplied    map[int]int                  // last applied per-lane budget (asymmetric ramp)
	laneBudgetProbeUntil map[int]time.Time            // force ≥ Initial after hard penalty expires

	contiguousCheckpoint int64           // persisted monotonic raw coverage; -2 = not loaded
	contigRateSamples    []ibdRateSample // contiguous tip samples for hole-fill blk/min
	// Coalesce async rawblocks_sync.json writes: many lanes used to spawn concurrent
	// SaveRawBlockSyncCheckpoint on the same .tmp path (Windows: rename → file not found).
	checkpointPending  store.RawBlockSyncCheckpoint
	checkpointDirty    bool
	checkpointFlushing bool
	checkpointWG       sync.WaitGroup

	throughputBoostUntil time.Time // low stored/min recovery window (hole race + ahead trim; no global budget clamp)

	// connectGapNeed is a height at or below the coverage tip whose body is not
	// in the store. Forward IBD must not rewind nextProbe across hundreds of
	// thousands of stored blocks to fetch it. connectGapKeep stops the
	// below-coverage claim sweep from dropping that getdata.
	connectGapNeed  int64
	connectGapSet   bool
	connectGapAsked time.Time
	connectGapKeep  map[int64]struct{}
	// connectGapPeer is the peer the last gap getdata went to, so a near-tip
	// re-ask goes to someone else instead of the peer that has not delivered.
	connectGapPeer string

	// tipRaceMu serializes the near-tip multi-peer getdata so two loops cannot
	// both observe a free hole and double-claim it. Network writes happen after unlock.
	tipRaceMu sync.Mutex
	// tipRaceHole / tipRaceAsked remember which peers were already asked for the
	// current hole so a re-race rotates to peers that have not been tried yet
	// instead of re-sending getdata to the same quiet sockets (guarded by tipRaceMu).
	tipRaceHole    int64
	tipRaceAsked   map[string]time.Time
	tipRaceLastAsk time.Time

	activeBatch map[int]*batchSlot // lane → in-progress getdata cancel (header rewind abort)
	batchGen    int

	// uiSnap caches the last successful IBD progress map for the dashboard. Live /api/p2p
	// must not block on s.mu during claimBatch/getdata (that left peer_dialing stubs with no rates).
	uiSnapMu sync.RWMutex
	uiSnap   map[string]interface{}
	// incidentsSnap caches IBDIncidentsSummary for non-blocking LiveFeed overlays.
	incidentsSnapMu sync.RWMutex
	incidentsSnap   map[string]interface{}
}

type batchSlot struct {
	gen     int
	cancel  context.CancelFunc
	started time.Time // when the lane reserved activeBatch (stall-cancel grace)
}

type bodyLease struct {
	hash      [32]byte
	ownerLane int
	peer      string
	claimedAt time.Time
	deadline  time.Time
	attempts  int
	raceLanes map[int]time.Time
}

// ensureBodyLeasesLocked imports claims that predate scheduler
// initialization and removes records whose read projection was cleared.
func (s *progressiveRawState) ensureBodyLeasesLocked() {
	if s == nil {
		return
	}
	if s.bodyLeases == nil {
		s.bodyLeases = make(map[int64]*bodyLease)
	}
	for h := range s.bodyLeases {
		if _, ok := s.inFlight[h]; !ok {
			delete(s.bodyLeases, h)
		}
	}
	for h, hash := range s.inFlight {
		if s.bodyLeases[h] != nil {
			continue
		}
		lane := 0
		if s.inFlightLane != nil {
			lane = s.inFlightLane[h]
		}
		at := time.Time{}
		if s.inFlightAt != nil {
			at = s.inFlightAt[h]
		}
		if at.IsZero() {
			at = time.Now().Add(-aheadInFlightTimeout)
		}
		peer := ""
		if s.laneAddr != nil {
			peer = s.laneAddr[lane]
		}
		s.bodyLeases[h] = &bodyLease{
			hash: hash, ownerLane: lane, peer: peer, claimedAt: at,
			deadline: at.Add(aheadInFlightTimeout), attempts: 1,
		}
	}
}

// ibdRateSample tracks cumulative blocks stored for a recent-window download rate.
type ibdRateSample struct {
	at  time.Time
	cum int64
}

const (
	ibdRateWindow    = 10 * time.Minute
	ibdRateMinWindow = 2 * time.Second
	// When contiguous tip has not advanced for this long, report 0 blk/min so ETA
	// does not keep advertising a stale burst rate while the hole is frozen.
	ibdContigRateStallAfter = 20 * time.Second
	ibdIngestRateStallAfter = 30 * time.Second
	ibdRateStallSampleEvery = 5 * time.Second
)

func (s *progressiveRawState) syncWorkerCount() int {
	if s == nil {
		return 1
	}
	s.mu.Lock()
	n := s.syncWorkers
	s.mu.Unlock()
	if n < 1 {
		return 1
	}
	return n
}

// laneForAddr picks a unique sync lane for a non-primary P2P link (lane 0 is reserved for the primary peer).
// Relays use a bounded pool above assist IDs. Growing syncWorkers per relay (live: 46 lanes)
// inflated download timeouts to 1h and leaked thousands of in-flight claims.
func (s *progressiveRawState) laneForAddr(addr string) int {
	if s == nil || addr == "" {
		return 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peerLane == nil {
		s.peerLane = make(map[string]int)
	}
	if id, ok := s.peerLane[addr]; ok && id > 0 {
		return id
	}
	used := make(map[int]struct{}, len(s.peerLane)+len(s.activeBatch)+len(s.laneAddr))
	for _, id := range s.peerLane {
		used[id] = struct{}{}
	}
	for lane := range s.activeBatch {
		used[lane] = struct{}{}
	}
	for lane := range s.laneAddr {
		used[lane] = struct{}{}
	}
	// Lane 0 is primary; 1..syncWorkers-1 are block-assist workers. Relays must not
	// reuse those IDs or ReleaseLaneInFlight on assist disconnect cancels relay getdata.
	start := 1
	if s.syncWorkers > 1 {
		start = s.syncWorkers
	}
	limit := start + defaultMaxOutbound
	id := -1
	for cand := start; cand < limit; cand++ {
		if _, taken := used[cand]; !taken {
			id = cand
			break
		}
	}
	if id < 0 {
		return -1
	}
	s.peerLane[addr] = id
	return id
}

func (s *progressiveRawState) peekLaneForAddr(addr string) int {
	if s == nil || addr == "" {
		return -1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peerLane == nil {
		return -1
	}
	id, ok := s.peerLane[addr]
	if !ok || id <= 0 {
		return -1
	}
	return id
}

// SetSyncParallelism configures height stripes for parallel getdata (include primary link in the count).
func (s *progressiveRawState) SetSyncParallelism(workers int) {
	if s == nil || workers < 1 {
		return
	}
	if workers > maxBlockAssistWorkers+1 {
		workers = maxBlockAssistWorkers + 1
	}
	s.mu.Lock()
	s.syncWorkers = workers
	s.mu.Unlock()
}

// PrepareAtStartup arms block download when headers.bin already has a chain but rawblocks/ lag.
// Call before P2P connect so assist workers and the main loop treat body sync as active immediately.
func (s *progressiveRawState) PrepareAtStartup(bs *BlockStoreCtx) {
	if s == nil || bs == nil || bs.Journal == nil || bs.Raw == nil {
		return
	}
	_ = EnsureLocalGenesis(bs)
	j := bs.Journal
	rs := bs.Raw
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return
	}
	cont := bs.ContiguousRawHeight()
	if j != nil {
		j.ReconcileCountCacheFromDisk()
	}
	low, err := LowestMissingForIBD(j, rs, cont, tip, bs)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inFlight == nil {
		s.inFlight = make(map[int64][32]byte)
	}
	if s.inFlightLane == nil {
		s.inFlightLane = make(map[int64]int)
	}
	if s.laneAddr == nil {
		s.laneAddr = make(map[int]string)
	}
	s.onTipChangedLocked(tip)
	if err != nil || low < 0 {
		s.idleFull = true
		if cont >= 0 {
			s.nextProbe = cont + 1
		} else {
			s.nextProbe = 0
		}
		return
	}
	s.idleFull = false
	// Stale rawblocks_sync.json can point above the contiguous frontier (e.g. resume at 667 while
	// heights 1-666 were never connected). Always fill from the lowest missing height first.
	if low >= 0 && (s.nextProbe < low || s.nextProbe > tip || (cont >= 0 && s.nextProbe > cont+1) || s.nextProbe > low) {
		s.nextProbe = low
	}
	if s.nextProbe < 0 {
		s.nextProbe = 0
	}
	if s.ibdStarted.IsZero() {
		s.ibdStarted = time.Now()
	}
	applog.Line("block", fmt.Sprintf("local headers at height %d (bodies through %d); block sync active from height %d", tip, cont, s.nextProbe))
}

func (s *progressiveRawState) noteBlocksStoredLocked(n int) {
	if s == nil || n <= 0 {
		return
	}
	if s.ibdStarted.IsZero() {
		s.ibdStarted = time.Now()
	}
	s.blocksStoredIBD += int64(n)
	s.lastStoredAt = time.Now()
	// Do not ease the stall ratchet on every ahead store: that snapped the timeout back to the
	// 2s Core floor mid-burst and thrash-disconnected tip+1 peers (pipeline collapse). Contiguous
	// advances still ease via noteContiguousTipLocked; disconnect cap stays at 16s.
	s.rateSamples = append(s.rateSamples, ibdRateSample{at: s.lastStoredAt, cum: s.blocksStoredIBD})
	cutoff := s.lastStoredAt.Add(-ibdRateWindow)
	i := 0
	for i < len(s.rateSamples) && s.rateSamples[i].at.Before(cutoff) {
		i++
	}
	if i > 0 {
		s.rateSamples = append([]ibdRateSample(nil), s.rateSamples[i:]...)
	}
}

// recentBlocksPerMinuteLocked returns blk/min over the last ~10 minutes (0 if window too short).
func (s *progressiveRawState) recentBlocksPerMinuteLocked() float64 {
	if s == nil || len(s.rateSamples) < 2 {
		return 0
	}
	first, last := s.rateSamples[0], s.rateSamples[len(s.rateSamples)-1]
	if !s.lastStoredAt.IsZero() && time.Since(s.lastStoredAt) >= ibdIngestRateStallAfter {
		return 0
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

// noteContiguousTipLocked records contiguous tip for hole-fill rate (dashboard ETA).
func (s *progressiveRawState) noteContiguousTipLocked(cont int64) {
	if s == nil || cont < 0 {
		return
	}
	s.clearSoftStallIfAdvancedLocked(cont)
	now := time.Now()
	if n := len(s.contigRateSamples); n > 0 && s.contigRateSamples[n-1].cum == cont {
		// Same height: still sample wall time so recentContiguous… decays to 0 on stall
		// instead of freezing the last burst rate for up to ibdRateWindow.
		if now.Sub(s.contigRateSamples[n-1].at) >= ibdRateStallSampleEvery {
			s.contigRateSamples = append(s.contigRateSamples, ibdRateSample{at: now, cum: cont})
			cutoff := now.Add(-ibdRateWindow)
			i := 0
			for i < len(s.contigRateSamples) && s.contigRateSamples[i].at.Before(cutoff) {
				i++
			}
			if i > 0 {
				s.contigRateSamples = append([]ibdRateSample(nil), s.contigRateSamples[i:]...)
			}
		}
		return
	}
	prev := int64(-1)
	if n := len(s.contigRateSamples); n > 0 {
		prev = s.contigRateSamples[n-1].cum
	}
	s.contigRateSamples = append(s.contigRateSamples, ibdRateSample{at: now, cum: cont})
	if cont > s.contiguousCheckpoint {
		s.contiguousCheckpoint = cont
		s.persistCheckpointLocked()
	}
	if prev < 0 || cont > prev {
		s.lastContigAdvanceAt = now
	}
	if prev >= 0 && cont > prev {
		s.orphanHoleSince = time.Time{}
		s.noteContiguousProgressStallTimeoutLocked()
		applog.Debug("ibd", "contiguous_advance prev="+formatInt64(prev)+" now="+formatInt64(cont)+
			" delta="+formatInt64(cont-prev))
	}
	cutoff := now.Add(-ibdRateWindow)
	i := 0
	for i < len(s.contigRateSamples) && s.contigRateSamples[i].at.Before(cutoff) {
		i++
	}
	if i > 0 {
		s.contigRateSamples = append([]ibdRateSample(nil), s.contigRateSamples[i:]...)
	}
}

// recentContiguousBlocksPerMinuteLocked is hole-fill blk/min (what operators mean by "stored").
func (s *progressiveRawState) recentContiguousBlocksPerMinuteLocked() float64 {
	if s == nil || len(s.contigRateSamples) < 2 {
		return 0
	}
	first, last := s.contigRateSamples[0], s.contigRateSamples[len(s.contigRateSamples)-1]
	// Last advance older than stall window → 0 so dock ETA shows estimating, not "6 years".
	lastAdvance := last.at
	for i := len(s.contigRateSamples) - 1; i > 0; i-- {
		if s.contigRateSamples[i].cum > s.contigRateSamples[i-1].cum {
			lastAdvance = s.contigRateSamples[i].at
			break
		}
		if i == 1 && s.contigRateSamples[0].cum == last.cum {
			lastAdvance = s.contigRateSamples[0].at
		}
	}
	if time.Since(lastAdvance) >= ibdContigRateStallAfter {
		return 0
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

// initProgressiveRawAtStartup restores checkpoint, arms sync lanes, and realigns the download probe.
func (s *progressiveRawState) initProgressiveRawAtStartup(chainDir string, bs *BlockStoreCtx, syncLanes int) {
	if s == nil || bs == nil {
		return
	}
	tip, _ := bs.Journal.TipHeight()
	cont := bs.ContiguousRawHeight()
	s.InitFromCheckpoint(chainDir, tip, cont)
	if bs != nil && s.contiguousCheckpoint >= 0 {
		bs.NoteTrustedContiguousFloor(s.contiguousCheckpoint)
		bs.TrySeedContiguousFromCheckpoint(s.contiguousCheckpoint)
	}
	if syncLanes > 0 {
		s.SetSyncParallelism(syncLanes)
	}
	s.PrepareAtStartup(bs)
	// Never SyncCheckpoint SoftSeed that jumped above the on-disk frontier (that wrote
	// rawblocks_sync.json to the header tip and hid the real IBD hole).
	if cont >= 0 && cont <= s.contiguousCheckpoint {
		s.SyncCheckpointToContiguous(cont)
		bs.NoteTrustedContiguousFloor(cont)
	} else if s.contiguousCheckpoint >= 0 && cont > s.contiguousCheckpoint {
		applog.Line("block", fmt.Sprintf("startup: SoftSeed contiguous %d above checkpoint %d; clamping SoftSeed to checkpoint", cont, s.contiguousCheckpoint))
		bs.ClampContiguousToHeight(s.contiguousCheckpoint)
	}
}

// InitFromCheckpoint restores nextProbe from rawblocks_sync.json when present.
// contiguous is the connected raw-body height (-1 if unknown); stale checkpoints far ahead of
// bodies are clamped so forward IBD always resumes from the lowest missing height.
func (s *progressiveRawState) InitFromCheckpoint(chainDir string, tip, contiguous int64) {
	s.chainDir = chainDir
	s.softStallFrontier = -1
	s.softStallPeer = ""
	s.softStallCount = 0
	s.ensureHoleReclaimNotifyLocked()
	if s.inFlight == nil {
		s.inFlight = make(map[int64][32]byte)
	}
	if s.inFlightLane == nil {
		s.inFlightLane = make(map[int64]int)
	}
	if chainDir == "" || tip < 0 {
		return
	}
	cp, err := store.LoadRawBlockSyncCheckpoint(chainDir)
	if err != nil {
		applog.Line("block", "rawblocks_sync checkpoint read: "+err.Error())
		return
	}
	s.contiguousCheckpoint = cp.ContiguousRawHeight
	if cp.NextProbeHeight < 0 || cp.NextProbeHeight > tip {
		return
	}
	probe := cp.NextProbeHeight
	if contiguous >= 0 && probe > contiguous+1 {
		old := probe
		probe = contiguous + 1
		if probe < 0 {
			probe = 0
		}
		applog.Line("block", fmt.Sprintf("rawblocks_sync checkpoint height %d ahead of contiguous %d; forward sync from %d (tip %d)", old, contiguous, probe, tip))
	} else if contiguous < 0 && probe > 0 {
		old := probe
		probe = 0
		applog.Line("block", fmt.Sprintf("rawblocks_sync checkpoint height %d with no contiguous bodies; forward sync from genesis (tip %d)", old, tip))
	} else {
		applog.Line("block", fmt.Sprintf("resuming raw block sync from height %d (tip %d)", probe, tip))
	}
	s.nextProbe = probe
}

func (s *progressiveRawState) persistCheckpointLocked() {
	if s.chainDir == "" {
		return
	}
	h := s.nextProbe
	if h < 0 {
		h = 0
	}
	cp := store.RawBlockSyncCheckpoint{NextProbeHeight: h}
	if s.contiguousCheckpoint >= -1 {
		cp.ContiguousRawHeight = s.contiguousCheckpoint
	}
	s.checkpointPending = cp
	s.checkpointDirty = true
	if s.checkpointFlushing {
		return
	}
	s.checkpointFlushing = true
	dir := s.chainDir
	// Disk write outside rawFill.mu - callers already hold s.mu. One flusher at a time
	// so concurrent claimBatch lanes cannot race the same .tmp rename on Windows.
	s.checkpointWG.Add(1)
	go s.flushCheckpoints(dir)
}

// WaitCheckpointFlush blocks until the background checkpoint writer is idle.
// Caller must not hold s.mu.
func (s *progressiveRawState) WaitCheckpointFlush() {
	if s != nil {
		s.checkpointWG.Wait()
	}
}

func (s *progressiveRawState) flushCheckpoints(dir string) {
	defer s.checkpointWG.Done()
	for {
		s.mu.Lock()
		if !s.checkpointDirty {
			s.checkpointFlushing = false
			s.mu.Unlock()
			return
		}
		cp := s.checkpointPending
		s.checkpointDirty = false
		s.mu.Unlock()
		if err := store.SaveRawBlockSyncCheckpoint(dir, cp); err != nil {
			applog.Line("block", "rawblocks_sync checkpoint write: "+err.Error())
		}
	}
}

// ReleaseLaneInFlight drops active getdata claims for one sync lane (primary disconnect / assist session end).
func (s *progressiveRawState) ReleaseLaneInFlight(lane int) int {
	if s == nil || lane < 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var freed int
	for h, w := range s.inFlightLane {
		if w != lane {
			continue
		}
		s.clearInFlightHeightLocked(h)
		freed++
	}
	if slot := s.activeBatch[lane]; slot != nil && slot.cancel != nil {
		slot.cancel()
		delete(s.activeBatch, lane)
	}
	if s.laneAddr != nil {
		if addr := s.laneAddr[lane]; addr != "" && s.peerLane != nil {
			delete(s.peerLane, addr)
		}
		delete(s.laneAddr, lane)
	}
	// Relays that got a lane but never sent getdata have no laneAddr entry;
	// without this their id stays reserved and the lane pool runs dry.
	for addr, id := range s.peerLane {
		if id == lane {
			delete(s.peerLane, addr)
		}
	}
	if freed > 0 {
		s.idleFull = false
		applog.Line("block", fmt.Sprintf("released %d in-flight block height(s) on sync lane %d (peer disconnected)", freed, lane))
	}
	delete(s.laneDownloadSince, lane)
	return freed
}

// releaseOrphanInFlight drops getdata claims whose lane has no live peer (relay/assist
// disconnect used to leak thousands of heights and freeze the contiguous hole).
func (s *progressiveRawState) releaseOrphanInFlight() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releaseOrphanInFlightLocked()
}

func (s *progressiveRawState) releaseOrphanInFlightLocked() int {
	if len(s.inFlight) == 0 && len(s.inFlightLane) == 0 {
		return 0
	}
	live := make(map[int]struct{}, len(s.activeBatch)+len(s.laneAddr))
	for lane := range s.activeBatch {
		live[lane] = struct{}{}
	}
	for lane := range s.laneAddr {
		live[lane] = struct{}{}
	}
	if len(live) == 0 {
		type keptClaim struct {
			hash  [32]byte
			lane  int
			at    time.Time
			lease *bodyLease
		}
		kept := make(map[int64]keptClaim)
		for h := range s.connectGapKeep {
			hash, ok := s.inFlight[h]
			if !ok {
				continue
			}
			kept[h] = keptClaim{hash: hash, lane: s.inFlightLane[h], at: s.inFlightAt[h], lease: s.bodyLeases[h]}
		}
		n := len(s.inFlight) - len(kept)
		s.inFlight = make(map[int64][32]byte, len(kept))
		s.inFlightLane = make(map[int64]int, len(kept))
		s.inFlightAt = make(map[int64]time.Time, len(kept))
		s.bodyLeases = make(map[int64]*bodyLease, len(kept))
		for h, c := range kept {
			s.inFlight[h] = c.hash
			s.inFlightLane[h] = c.lane
			s.inFlightAt[h] = c.at
			if c.lease != nil {
				s.bodyLeases[h] = c.lease
			}
		}
		if n > 0 {
			s.idleFull = false
			applog.Line("block", fmt.Sprintf("released %d orphan in-flight height(s) (no live download peer)", n))
		}
		return n
	}
	freed := 0
	for h, lane := range s.inFlightLane {
		if _, ok := live[lane]; ok {
			continue
		}
		if _, keep := s.connectGapKeep[h]; keep {
			continue
		}
		s.clearInFlightHeightLocked(h)
		freed++
	}
	for h := range s.inFlight {
		if _, ok := s.inFlightLane[h]; ok {
			continue
		}
		if _, keep := s.connectGapKeep[h]; keep {
			continue
		}
		s.clearInFlightHeightLocked(h)
		freed++
	}
	if freed > 0 {
		s.idleFull = false
		applog.Line("block", fmt.Sprintf("released %d orphan in-flight height(s) (download peer gone)", freed))
	}
	return freed
}

// expireStaleInFlightLocked drops getdata claims past MemeBlocks timeouts.
// Near-hole (contiguous+1..+holeRace) uses holeInFlightTimeout (8s); others aheadInFlightTimeout (20s).
// Caller must hold s.mu.
func (s *progressiveRawState) expireStaleInFlightLocked(cont int64) int {
	if s == nil || len(s.inFlight) == 0 {
		return 0
	}
	s.ensureBodyLeasesLocked()
	frontier := cont + 1
	if cont < 0 {
		frontier = 0
	}
	holeHi := frontier + int64(holeRace) - 1
	now := time.Now()
	freed := 0
	for h := range s.inFlight {
		to := aheadInFlightTimeout
		if _, keep := s.connectGapKeep[h]; keep {
			// A connect hole sits far under the coverage tip. The short ahead
			// timeout dropped the claim before the block reply arrived.
			to = asyncBodyClaimKeep
		} else if h >= frontier && h <= holeHi {
			to = asyncBodyClaimKeep
		}
		lease := s.bodyLeases[h]
		if lease != nil {
			lease.deadline = lease.claimedAt.Add(to)
			for lane, deadline := range lease.raceLanes {
				if !deadline.After(now) {
					delete(lease.raceLanes, lane)
				}
			}
		}
		if lease != nil && lease.deadline.After(now) {
			continue
		}
		s.clearInFlightHeightLocked(h)
		freed++
	}
	if freed > 0 {
		s.idleFull = false
	}
	return freed
}

func (s *progressiveRawState) noteInFlightLocked(h int64, hash [32]byte, lane int) {
	if s == nil || h < 0 {
		return
	}
	if s.inFlight == nil {
		s.inFlight = make(map[int64][32]byte)
	}
	if s.inFlightLane == nil {
		s.inFlightLane = make(map[int64]int)
	}
	if s.inFlightAt == nil {
		s.inFlightAt = make(map[int64]time.Time)
	}
	if s.bodyLeases == nil {
		s.bodyLeases = make(map[int64]*bodyLease)
	}
	now := time.Now()
	peer := ""
	if s.laneAddr != nil {
		peer = s.laneAddr[lane]
	}
	attempts := 1
	if old := s.bodyLeases[h]; old != nil {
		attempts = old.attempts + 1
	}
	s.bodyLeases[h] = &bodyLease{
		hash: hash, ownerLane: lane, peer: peer, claimedAt: now,
		deadline: now.Add(aheadInFlightTimeout), attempts: attempts,
	}
	s.inFlight[h] = hash
	s.inFlightLane[h] = lane
	s.inFlightAt[h] = now
}

func (s *progressiveRawState) clearInFlightHeightLocked(h int64) {
	if s == nil || h < 0 {
		return
	}
	delete(s.inFlight, h)
	delete(s.inFlightLane, h)
	delete(s.inFlightAt, h)
	delete(s.bodyLeases, h)
}

// releaseStaleInFlightBelowContiguousLocked drops getdata claims at or below the contiguous tip.
// Those heights are already covered (or unreachable as the download frontier) and otherwise
// poison claimBatch into treating min(inFlight) as the hole.
func (s *progressiveRawState) releaseStaleInFlightBelowContiguousLocked(cont int64) int {
	if s == nil || len(s.inFlight) == 0 {
		return 0
	}
	frontier := cont + 1
	if cont < 0 {
		frontier = 0
	}
	freed := 0
	for h := range s.inFlight {
		if h >= frontier {
			continue
		}
		if _, keep := s.connectGapKeep[h]; keep {
			continue
		}
		s.clearInFlightHeightLocked(h)
		freed++
	}
	if freed > 0 {
		s.idleFull = false
	}
	return freed
}

// cancelLanesWithNoInFlightLocked cancels activeBatch slots whose lane owns no remaining
// inFlight heights (typical after releasing stale-below-contiguous claims). Caller holds s.mu.
func (s *progressiveRawState) cancelLanesWithNoInFlightLocked() int {
	if s == nil || len(s.activeBatch) == 0 {
		return 0
	}
	live := make(map[int]struct{}, len(s.inFlightLane))
	for _, lane := range s.inFlightLane {
		live[lane] = struct{}{}
	}
	canceled := 0
	for lane, slot := range s.activeBatch {
		if _, ok := live[lane]; ok {
			continue
		}
		if slot != nil && slot.cancel != nil {
			slot.cancel()
		}
		delete(s.activeBatch, lane)
		canceled++
	}
	return canceled
}

// laneBatchPastStallFloorLocked is true when this lane's active getdata window has aged
// past the stall floor. Fresh batches must not be canceled by peer workers' unstick loops
// (live: freed=0 cancel spam → ~9 contig/min with ahead=0).
// Caller holds s.mu.
func (s *progressiveRawState) laneBatchPastStallFloorLocked(lane int, tip, cont int64) bool {
	floor := s.stallTimeoutFloorForLocked(tip, cont)
	if floor < blockStallingTimeoutDefault {
		floor = blockStallingTimeoutDefault
	}
	if slot := s.activeBatch[lane]; slot != nil && !slot.started.IsZero() {
		return time.Since(slot.started) >= floor
	}
	if since, ok := s.laneDownloadSince[lane]; ok && !since.IsZero() {
		return time.Since(since) >= floor
	}
	// Ghost slot (tests / crash leftovers): treat as hung so tip+1 can be reclaimed.
	return true
}

// laneActiveBatchHung reports whether this lane's activeBatch is past the stall floor
// (safe to cancel). Uses live tip/cont when bs is available.
func (s *progressiveRawState) laneActiveBatchHung(bs *BlockStoreCtx, lane int) bool {
	if s == nil || lane < 0 {
		return false
	}
	tip, cont := int64(-1), int64(-1)
	if bs != nil {
		cont = bs.ContiguousRawHeight()
		if bs.Journal != nil {
			if th, err := bs.Journal.TipHeight(); err == nil {
				tip = th
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if tip < 0 {
		tip = s.lastTip
	}
	if cont < 0 {
		cont = s.contiguousCheckpoint
	}
	return s.laneBatchPastStallFloorLocked(lane, tip, cont)
}

// unstickStaleBelowContiguous releases below-contiguous inFlight claims and cancels hung
// lanes so tip+1 can be claimed. Safe to call without holding s.mu.
func (s *progressiveRawState) unstickStaleBelowContiguous(bs *BlockStoreCtx) (freed, canceled int) {
	if s == nil {
		return 0, 0
	}
	cont := int64(-1)
	if bs != nil {
		// Absorb bodies already on disk so stale inFlight below the true tip is released.
		// Without this, lanes sat at budget on heights behind contiguous and never claimed tip+1
		// (live: inflight=30, hole free, ahead=0, empty_claim_streak high, ~40 contig/min).
		bs.extendContiguousIfNextStored()
		cont = bs.ContiguousRawHeight()
	}
	s.mu.Lock()
	freed = s.releaseStaleInFlightBelowContiguousLocked(cont)
	// Only force-cancel empty lanes immediately after releasing stale claims they owned.
	// Otherwise every pump tick canceled productive near-tip getdata windows (freed=0 spam).
	if freed > 0 {
		canceled = s.cancelLanesWithNoInFlightLocked()
	}
	// Hole free with only-stale or empty ahead: cancel activeBatch slots that still look
	// "busy" solely because they hold heights <= contiguous (already deleted above) or that
	// own no height >= tip+1 - otherwise startBatch never runs on those lanes.
	// Age-gate cancels so a lane mid-getdata (inFlight briefly empty between pipeline waves,
	// or awaiting first hash) is not aborted by another worker's unstick.
	if cont >= 0 {
		frontier := cont + 1
		if _, holeBusy := s.inFlight[frontier]; !holeBusy {
			// Drop ghost race claims / peer-miss so tip+1 is claimable again.
			s.clearFrontierClaimsLocked(frontier)
			if s.heightPeerMiss != nil {
				delete(s.heightPeerMiss, frontier)
			}
			tip := s.lastTip
			if bs != nil && bs.Journal != nil {
				if th, err := bs.Journal.TipHeight(); err == nil && th >= 0 {
					tip = th
				}
			}
			for lane, slot := range s.activeBatch {
				ownsFrontierOrAhead := false
				for h, l := range s.inFlightLane {
					if l == lane && h >= frontier {
						ownsFrontierOrAhead = true
						break
					}
				}
				if ownsFrontierOrAhead {
					continue
				}
				if !s.laneBatchPastStallFloorLocked(lane, tip, cont) {
					continue
				}
				if slot != nil && slot.cancel != nil {
					slot.cancel()
					canceled++
				}
				delete(s.activeBatch, lane)
			}
		}
	}
	if freed > 0 || canceled > 0 {
		s.signalHoleReclaimLocked()
	}
	s.mu.Unlock()
	return freed, canceled
}

// ResetInFlightForHeaderRewind clears in-flight getdata claims during header journal truncate.
// Does not rescan the journal (PrepareAtStartup) so truncate is not blocked on progressiveRawState.mu.
func (s *progressiveRawState) ResetInFlightForHeaderRewind() {
	if s == nil {
		return
	}
	s.cancelAllActiveBatches()
	s.mu.Lock()
	s.inFlight = make(map[int64][32]byte)
	s.inFlightLane = make(map[int64]int)
	s.inFlightAt = make(map[int64]time.Time)
	s.laneAddr = make(map[int]string)
	s.peerLane = make(map[string]int)
	s.laneDownloadSince = make(map[int]time.Time)
	s.stallingSince = time.Time{}
	s.idleFull = false
	s.mu.Unlock()
}

// ResetAfterChainTruncate clears in-flight claims and re-arms forward sync from the lowest missing height.
func (s *progressiveRawState) ResetAfterChainTruncate(bs *BlockStoreCtx) {
	if s == nil || bs == nil {
		return
	}
	s.ResetInFlightForHeaderRewind()
	s.PrepareAtStartup(bs)
}

// realignProbeToConnectFrontier forces block download back to the height ConnectTip needs.
// During phase-1 body IBD this is a no-op: MemeBlocks always fetches bodyTip+1 ahead, never
// yanks the window back toward chainActive.
func (s *progressiveRawState) realignProbeToConnectFrontier(bs *BlockStoreCtx, missingHeight int64) {
	if s == nil || bs == nil || bs.Journal == nil || bs.Raw == nil || missingHeight < 0 {
		return
	}
	if ShouldFreezeSecondaryWorkDuringBodyIBD(bs) {
		return
	}
	bs.RefreshContiguousTip()
	j := bs.Journal
	tip, err := j.TipHeight()
	if err != nil || tip < 0 || missingHeight > tip {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Coverage already claims this height, but the body is not stored. Moving
	// nextProbe back would make planClaimRange skip it (the cursor jumps to
	// coverage+1). Remember the height so the peer loop can getdata it directly.
	if bs.ContiguousRawHeight() >= missingHeight {
		s.connectGapNeed = missingHeight
		s.connectGapSet = true
		return
	}
	prev := s.nextProbe
	if prev >= 0 && prev-missingHeight > int64(blockDownloadWindow) {
		return
	}
	s.idleFull = false
	s.nextProbe = missingHeight
	if s.nextProbe != prev {
		applog.Line("block", fmt.Sprintf("connect body gap: sync cursor %d → %d (chainActive needs height %d)", prev, s.nextProbe, missingHeight))
		s.persistCheckpointLocked()
	}
}

// realignProbeToLowestMissing resets nextProbe to the first missing height (e.g. after IBD stall).
func (s *progressiveRawState) realignProbeToLowestMissing(bs *BlockStoreCtx) {
	if s == nil || bs == nil || bs.Journal == nil || bs.Raw == nil {
		return
	}
	j := bs.Journal
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.nextProbe
	s.recomputeSyncCursorLocked(j, bs.Raw, bs.ContiguousRawHeight(), tip, bs.chainNet(), ConnectFrontierHeight(bs), bs)
	if !s.idleFull && s.nextProbe != prev {
		applog.Line("block", fmt.Sprintf("IBD stall recovery: sync cursor %d → %d (lowest missing height)", prev, s.nextProbe))
		s.persistCheckpointLocked()
	}
}

// SyncCheckpointToContiguous updates rawblocks_sync.json to the forward download frontier.
func (s *progressiveRawState) SyncCheckpointToContiguous(cont int64) {
	if s == nil || s.chainDir == "" || cont < -1 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var want int64
	if cont < 0 {
		want = 0 // genesis may still be missing (ContiguousRawHeight -1)
	} else {
		want = cont + 1
	}
	if s.nextProbe != want {
		s.nextProbe = want
	}
	s.contiguousCheckpoint = cont
	s.persistCheckpointLocked()
}

// ForceContiguousCheckpointFloor rewrites rawblocks_sync.json and SoftSeed when SoftSeed
// previously persisted a tip-high checkpoint that skipped a real hole.
func (s *progressiveRawState) ForceContiguousCheckpointFloor(bs *BlockStoreCtx, floor int64) {
	if s == nil || floor < -1 {
		return
	}
	if bs != nil {
		bs.ClampContiguousToHeight(floor)
		bs.NoteTrustedContiguousFloor(floor)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.contiguousCheckpoint < 0 || floor < s.contiguousCheckpoint {
		s.contiguousCheckpoint = floor
		if floor < 0 {
			s.nextProbe = 0
		} else {
			s.nextProbe = floor + 1
		}
		s.idleFull = false
		s.persistCheckpointLocked()
		applog.Line("block", fmt.Sprintf("forced rawblocks_sync contiguous floor to %d (next probe %d)", floor, s.nextProbe))
	}
}

func (s *progressiveRawState) OnTipChanged(tip int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onTipChangedLocked(tip)
}

func (s *progressiveRawState) onTipChangedLocked(tip int64) {
	if tip != s.lastTip {
		if tip > s.lastTip {
			// Core FindNextBlocksToDownload runs on the same turn headers advance.
			// idleFull was set because bodies had caught the previous tip; leaving it
			// set made the next header batch produce no getdata.
			s.idleFull = false
			s.signalHoleReclaimLocked()
		}
		s.lastTip = tip
	}
}

func (s *progressiveRawState) useShortReadDeadline() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.idleFull
}

// bodiesDownloadActive is true when forward block IBD should run (guards against stale idleFull).
func (s *progressiveRawState) bodiesDownloadActive(bs *BlockStoreCtx) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	idle := s.idleFull
	s.mu.Unlock()
	if BlockDownloadDeferredForHeaders(bs) {
		return false
	}
	if !idle {
		return true
	}
	return bs != nil && BodiesBehindHeaders(bs)
}

func (s *progressiveRawState) laneHasActiveBatch(lane int) bool {
	if s == nil || lane < 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.activeBatch[lane]
	return slot != nil && slot.cancel != nil
}

// laneHasInFlight reports whether this sync lane still owns claimed getdata heights.
func (s *progressiveRawState) laneHasInFlight(lane int) bool {
	if s == nil || lane < 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inFlightLane == nil {
		return false
	}
	for h, l := range s.inFlightLane {
		if l != lane {
			continue
		}
		if _, ok := s.inFlight[h]; ok {
			return true
		}
	}
	return false
}

// frontierClaimAbandonedLocked reports a getdata claim that has not been answered.
// Caller must hold s.mu. Bitcoin Core reassigns a block after BLOCK_STALLING_TIMEOUT.
// A batch slot must not keep that claim forever: the read can sit until the 5 minute
// download timeout while every other peer skips the height.
func (s *progressiveRawState) frontierClaimAbandonedLocked(h int64) bool {
	if s == nil || h < 0 {
		return false
	}
	if _, ok := s.inFlight[h]; !ok {
		return false
	}
	at, ok := s.inFlightAt[h]
	return !ok || at.IsZero() || time.Since(at) >= asyncBodyClaimKeep
}

// heightInFlight reports whether height h has a live getdata claim.
// A claim older than holeInFlightTimeout is abandoned: the read loop that owned
// it already returned, and leaving the mark set made every lane skip a new getdata
// (live: headers +9, inflight counters 0, contiguous frozen).
func (s *progressiveRawState) heightInFlight(h int64) bool {
	if s == nil || h < 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.inFlight[h]; !ok {
		return false
	}
	at, stamped := s.inFlightAt[h]
	if !stamped || at.IsZero() || time.Since(at) >= asyncBodyClaimKeep {
		s.clearInFlightHeightLocked(h)
		return false
	}
	return true
}

// hasInFlightHeights is true when claimed getdata heights are outstanding (not merely a
// hung activeBatch slot with an empty inFlight map).
func (s *progressiveRawState) hasInFlightHeights() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureBodyLeasesLocked()
	return len(s.bodyLeases) > 0
}

// hasActiveBatchSlots is true when a getdata read loop still owns a lane.
// An empty inFlight map with a live cancel func is a hung batch, not "nothing requested".
func (s *progressiveRawState) hasActiveBatchSlots() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, slot := range s.activeBatch {
		if slot != nil && slot.cancel != nil {
			return true
		}
	}
	return false
}

// hasDownloadInFlight reports outstanding claimed heights. Hung activeBatch with empty
// inFlight must NOT count as "download busy" (that froze assist rotate + index yield).
func (s *progressiveRawState) hasDownloadInFlight() bool {
	return s.hasInFlightHeights()
}

func (s *progressiveRawState) downloadQueueStats() (inFlight, workers int) {
	if s == nil {
		return 0, 1
	}
	s.mu.Lock()
	inFlight = len(s.bodyLeases)
	if inFlight == 0 {
		inFlight = len(s.inFlight)
	}
	workers = s.syncWorkers
	s.mu.Unlock()
	if workers < 1 {
		workers = 1
	}
	return inFlight, workers
}

func (s *progressiveRawState) cancelLaneActiveBatch(lane int) bool {
	if s == nil || lane < 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.activeBatch[lane]
	if slot == nil || slot.cancel == nil {
		return false
	}
	slot.cancel()
	delete(s.activeBatch, lane)
	return true
}

// startBatch begins a getdata window for one lane.
// During phase-1 body IBD, an existing batch is cancelled and replaced so the lane can
// keep topping the pipe (MemeBlocks overlapping getdata). Near tip, ok=false preserves
// the prior batch so relay sessions do not abort assist downloads.
func (s *progressiveRawState) startBatch(lane int, parent context.Context, d time.Duration) (ctx context.Context, end func(), ok bool) {
	return s.startBatchOpt(lane, parent, d, false)
}

// startBatchAllowOverlap cancels any in-flight batch slot on this lane and starts a new one.
func (s *progressiveRawState) startBatchAllowOverlap(lane int, parent context.Context, d time.Duration) (ctx context.Context, end func(), ok bool) {
	return s.startBatchOpt(lane, parent, d, true)
}

func (s *progressiveRawState) startBatchOpt(lane int, parent context.Context, d time.Duration, allowOverlap bool) (ctx context.Context, end func(), ok bool) {
	s.mu.Lock()
	if s.activeBatch == nil {
		s.activeBatch = make(map[int]*batchSlot)
	}
	if old := s.activeBatch[lane]; old != nil && old.cancel != nil {
		if !allowOverlap {
			s.mu.Unlock()
			return nil, nil, false
		}
		old.cancel()
		delete(s.activeBatch, lane)
	}
	s.batchGen++
	gen := s.batchGen
	s.mu.Unlock()

	var batchCtx context.Context
	var cancel context.CancelFunc
	if d <= 0 {
		batchCtx, cancel = context.WithCancel(parent)
	} else {
		batchCtx, cancel = context.WithTimeout(parent, d)
	}
	s.mu.Lock()
	if old := s.activeBatch[lane]; old != nil && old.cancel != nil {
		if !allowOverlap {
			s.mu.Unlock()
			cancel()
			return nil, nil, false
		}
		old.cancel()
		delete(s.activeBatch, lane)
	}
	s.activeBatch[lane] = &batchSlot{gen: gen, cancel: cancel, started: time.Now()}
	s.mu.Unlock()

	return batchCtx, func() {
		cancel()
		s.mu.Lock()
		if slot := s.activeBatch[lane]; slot != nil && slot.gen == gen {
			delete(s.activeBatch, lane)
		}
		s.mu.Unlock()
	}, true
}

// watchFrontierStall cancels this lane's getdata when Core BLOCK_STALLING_TIMEOUT fires
// while ReadMessage is blocked (live: ahead blocks kept resetting the 30s deadline and
// stall was only checked between batches).
func (s *progressiveRawState) watchFrontierStall(ctx context.Context, bs *BlockStoreCtx, scorer *BlockPeerScorer, book *AddrBook, lane int) func() {
	if s == nil || ctx == nil {
		return func() {}
	}
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done) }) }
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-t.C:
				if scorer == nil {
					continue
				}
				if peer, stalled := s.maybePenalizeStallingPeer(bs, scorer, book); stalled {
					_ = peer
					_ = lane
					return
				}
			}
		}
	}()
	return stop
}

func (s *progressiveRawState) cancelAllActiveBatches() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for lane, slot := range s.activeBatch {
		if slot != nil && slot.cancel != nil {
			slot.cancel()
			n++
		}
		delete(s.activeBatch, lane)
	}
	if n > 0 {
		s.idleFull = false
		// Core FindNextBlocksToDownload reassigns immediately after map updates - wake pumps.
		s.signalHoleReclaimLocked()
	}
	return n
}

func (s *progressiveRawState) recomputeSyncCursorLocked(j *store.HeaderJournal, rs *store.RawBlockStore, contiguous, headerTip int64, net chain.Network, connectNext int64, bs *BlockStoreCtx) {
	tip := capBodyDownloadTip(bs, headerTip)
	if tip < 0 {
		s.idleFull = true
		return
	}
	// Caller holds s.mu. While bodies lag headers the next getdata height is
	// contiguous+1 (Core walks pindexBestHeader in memory). Stat/locator probes
	// here froze every lane: this lock is the getdata scheduler.
	var low int64
	var err error
	if shouldSkipDiskBodyProbe(bs) && contiguous >= 0 {
		low = contiguous + 1
		if low > tip {
			low = -1
		}
	} else {
		low, err = store.LowestMissingAfterContiguous(j, rs, contiguous, tip, net)
		if low < 0 && contiguous < tip {
			if contiguous < 0 {
				low = 0
			} else {
				low = contiguous + 1
			}
		}
		low = PreferConnectFrontierMissing(j, rs, low, connectNext, net)
	}
	if err != nil {
		s.idleFull = false
		return
	}
	// Never pull nextProbe behind contiguous+1 via min(inFlight). Stale below-tip claims
	// used to yank the cursor and keep getdata targeting already-covered heights.
	frontier := contiguous + 1
	if contiguous < 0 {
		frontier = 0
	}
	for h := range s.inFlight {
		if h < frontier {
			continue
		}
		if low < 0 || h < low {
			low = h
		}
	}
	if low >= 0 && low < frontier {
		low = frontier
		if tip >= 0 && low > tip {
			low = -1
		}
	}
	if low < 0 {
		s.idleFull = true
		if contiguous >= 0 {
			s.nextProbe = contiguous + 1
		} else {
			s.nextProbe = 0
		}
	} else {
		s.idleFull = false
		s.nextProbe = low
	}
}

// ResumeAfterSnapshotReplay clears replay-idle state and realigns download toward the header tip.
func (s *progressiveRawState) ResumeAfterSnapshotReplay(bs *BlockStoreCtx) {
	if s == nil || bs == nil || bs.Journal == nil || bs.Raw == nil {
		return
	}
	j := bs.Journal
	headerTip, err := j.TipHeight()
	if err != nil || headerTip < 0 {
		return
	}
	cont := bs.ContiguousRawHeight()
	s.mu.Lock()
	prevProbe := s.nextProbe
	wasIdle := s.idleFull
	s.recomputeSyncCursorLocked(j, bs.Raw, cont, headerTip, bs.chainNet(), ConnectFrontierHeight(bs), bs)
	if cont < headerTip {
		s.idleFull = false
	}
	s.persistCheckpointLocked()
	probe := s.nextProbe
	idle := s.idleFull
	s.mu.Unlock()
	if wasIdle && !idle && cont < headerTip {
		applog.Line("block", fmt.Sprintf("snapshot replay done: resuming forward body IBD toward header height %d (bodies through %d, probe %d → %d)",
			headerTip, cont, prevProbe, probe))
	}
}

// pickParallelChunkClaim assigns missing heights for this lane.
// MemeBlocks claimBatch: walk [lowMissing, downloadTip], skip in-flight/staged, fill up to batchCap.
// Do NOT collapse to a hole-only window when tip+1 is free - that starved the 4096 ahead pipe.
func (s *progressiveRawState) pickParallelChunkClaim(
	bs *BlockStoreCtx,
	j *store.HeaderJournal,
	rs *store.RawBlockStore,
	workerID, workers, batchCap int,
	lowMissing, probeStart, stripeTip, downloadTip int64,
) rawBatchClaim {
	if batchCap < 1 {
		batchCap = progressiveBatchSize
	}
	hi := downloadTip
	if stripeTip >= 0 && stripeTip < hi {
		hi = stripeTip
	}
	probe := lowMissing
	if probeStart > probe {
		probe = probeStart
	}
	if probe < 0 {
		probe = 0
	}
	if lowMissing < 0 {
		lowMissing = probe
	}
	return s.planClaimRange(bs, j, rs, probe, lowMissing, hi, downloadTip, lowMissing, workerID, workers)
}

// claimBatch reserves up to progressiveBatchSize consecutive missing heights for one sync lane.
func (s *progressiveRawState) claimBatch(bs *BlockStoreCtx, workerID int) (rawBatchClaim, bool) {
	var empty rawBatchClaim
	if bs == nil || bs.Raw == nil || bs.Journal == nil {
		return empty, false
	}
	if BlockDownloadDeferredForHeaders(bs) {
		return empty, false
	}
	s.ensureBodyDownloadArmed(bs)
	s.mu.Lock()
	if s.inFlight == nil {
		s.inFlight = make(map[int64][32]byte)
	}
	if s.inFlightLane == nil {
		s.inFlightLane = make(map[int64]int)
	}
	idle := s.idleFull
	diskPaused := s.diskPressurePaused
	writePaused := false
	if workerID < 0 {
		workerID = 0
	}
	workers := s.syncWorkers
	if workers < 1 {
		workers = 1
	}
	if workers > maxBlockAssistWorkers+1 {
		workers = maxBlockAssistWorkers + 1
	}
	nextProbe := s.nextProbe
	s.mu.Unlock()

	j := bs.Journal
	rs := bs.Raw
	// Staged tip+1 is the writer's job. Draining here ran PutValidated on every
	// getdata lane and froze the P2P pipe at disk/locator speed (~12 blk/s live)
	// with inflight=0 while drain walked the RAM stage.
	if c := bs.ContiguousRawHeight(); c >= 0 && bs.stagedHoleBlocksFetch(c+1) {
		// Young staged tip+1 is the writer's job. An aged one was just dropped.
	}
	// MemeBlocks only collapses the window when RAM staging is >= 85% full.
	// Write-behind is a disk ingest buffer: pausing getdata on it left stage empty
	// and every lane racing ~16 hole heights (1 in-flight, empty_claim_streak).
	if bs != nil && bs.DownloadStageNearCapacity(ibdWriteBehindClaimPauseFrac) {
		writePaused = true
	}
	if idle || diskPaused {
		return empty, false
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return empty, false
	}
	s.mu.Lock()
	s.onTipChangedLocked(tip)
	if s.nextProbe < 0 {
		s.nextProbe = 0
	}
	if nextProbe < 0 {
		nextProbe = 0
	}
	s.mu.Unlock()

	// Do NOT RefreshContiguousTip here: HasStoredBody under contiguousMu on every claim
	// serialized all lanes + LiveFeed and made the Web UI look dead. Contiguous advances
	// on Put (noteBlockStoredAt / extendContiguousIfNextStored when hole is on disk).
	s.mu.Lock()
	cpFloor := s.contiguousCheckpoint
	s.mu.Unlock()
	contiguous := bs.EffectiveContiguousForIBD(cpFloor)
	if bs.utxoAheadOfStoredBodies() {
		bs.RampReplayContiguousFromDisk()
		contiguous = bs.EffectiveContiguousForIBD(cpFloor)
	}
	downloadTip := capBodyDownloadTip(bs, tip)
	lowMissing, err := LowestMissingForIBD(j, rs, contiguous, tip, bs)
	if err != nil {
		return empty, false
	}
	holeOnly := false
	if writePaused {
		// MemeBlocks staging pressure: collapse the claim window to holeRace only.
		if lowMissing < 0 {
			return empty, false
		}
		holeOnly = true
	}
	// Drop claims already behind the contiguous tip (yanked cursor / hybrid re-claims).
	// Then NEVER redefine lowMissing as min(inFlight): when the hole is free and ahead
	// heights are claimed, min(inFlight) skips contiguous+1 and saturates the window so
	// claimBatch returns empty forever (0 blk/min with peers still connected).
	s.mu.Lock()
	s.maybeReleaseStaleInFlightBelowContiguousLocked(contiguous)
	s.mu.Unlock()
	if lowMissing >= 1 && nextProbe > lowMissing {
		nextProbe = lowMissing
	}
	probeStart := lowMissing
	if probeStart < 0 {
		probeStart = 0
	}
	if lowMissing < 0 {
		s.mu.Lock()
		s.idleFull = true
		s.nextProbe = tip + 1
		s.persistCheckpointLocked()
		s.mu.Unlock()
		return empty, false
	}
	batchCap := s.peerInFlightBudget(bs, workerID)
	if batchCap < 1 {
		batchCap = progressiveBatchSize
	}
	s.mu.Lock()
	// MemeBlocks: only collapse the claim window under staging/write-behind pressure.
	// Tip+1 free must NOT force hole-only - peers fill [tip+1, tip+4096] continuously.
	if writePaused && lowMissing >= 0 {
		holeOnly = true
		s.clearFrontierClaimsLocked(lowMissing)
	} else if lowMissing >= 0 {
		if _, holeBusy := s.inFlight[lowMissing]; !holeBusy {
			s.clearFrontierClaimsLocked(lowMissing)
			if s.emptyClaimStreak >= 2 && s.heightPeerMiss != nil {
				delete(s.heightPeerMiss, lowMissing)
			}
		}
	}
	// Drop only heights past the live budget. A healthy body-IBD lane at 256 is left
	// alone. The old gate (budget < 16) never ran during body IBD, so a lane that
	// had already piled past 256 kept every claim until the process was killed.
	if trimmed := s.trimLaneInFlightToBudgetLocked(workerID, batchCap); trimmed > 0 {
		applog.Line("block", fmt.Sprintf("trimmed %d excess in-flight height(s) on lane %d to budget %d", trimmed, workerID, batchCap))
	}
	_, holeBusy := s.inFlight[lowMissing]
	s.mu.Unlock()
	if holeOnly {
		// Staging pressure: claim holeRace only (MemeBlocks stageN ≥ 85%).
		holeBatch := holeRace
		if holeBatch > batchCap {
			holeBatch = batchCap
		}
		if holeBatch < 1 {
			holeBatch = 1
		}
		batchCap = holeBatch
		downloadTip = lowMissing + int64(holeBatch) - 1
		if tip >= 0 && downloadTip > tip {
			downloadTip = tip
		}
	}
	useChunks := !holeOnly && workers > 1 && shouldUseParallelBatchChunks(bs, lowMissing)
	// Dual-queue: never collapse downloadTip to hole+N for the whole claim path, and never
	// refuse ahead striping when the window is saturated but the hole is taken. Hole racing
	// uses holeFillBatchSize inside pickParallelChunkClaim; ahead keeps the full tip.
	stripeTip := forwardIBDStripeTipFor(bs, lowMissing, downloadTip, workers)

	var claim rawBatchClaim
	if useChunks || (bs != nil && BodiesBehindHeaders(bs) && !holeOnly) {
		// MemeBlocks fat pipe: always claim across the download window (chunks or flat).
		claim = s.pickParallelChunkClaim(bs, j, rs, workerID, workers, batchCap, lowMissing, probeStart, stripeTip, downloadTip)
	} else {
		stripeWorkers := workers
		if shouldFillContiguousFrontierFirst(bs, lowMissing) {
			stripeWorkers = 1
		}
		stripeID := workerID
		if stripeWorkers == 1 || workerID >= stripeWorkers {
			stripeWorkers = 1
			stripeID = 0
		}
		stripeLo, stripeHi, ok := syncStripeBounds(lowMissing, stripeTip, stripeID, stripeWorkers)
		if !ok {
			return empty, false
		}
		rangeLo, rangeHi := stripeLo, stripeHi
		probe := probeStart
		if probe < rangeLo {
			probe = rangeLo
		}
		if !s.mayClaimContiguousHole(bs, workerID, workers, lowMissing, holeBusy) && lowMissing >= 0 {
			if holeBusy {
				if probe <= lowMissing {
					probe = lowMissing + 1
				}
				if rangeLo <= lowMissing {
					rangeLo = lowMissing + 1
				}
			}
			if rangeLo > rangeHi {
				return empty, false
			}
		}
		claim = s.planClaimRange(bs, j, rs, probe, rangeLo, rangeHi, downloadTip, lowMissing, workerID, workers)
		if len(claim.heights) == 0 && workers > 1 && lowMissing >= 0 {
			aheadLo := lowMissing
			if holeBusy {
				aheadLo = lowMissing + 1
			}
			if aheadLo <= downloadTip {
				claim = s.planClaimRange(bs, j, rs, aheadLo, aheadLo, stripeTip, downloadTip, lowMissing, workerID, workers)
			}
		}
	}
	if len(claim.heights) == 0 {
		// Hole-only empty: body may already be on disk - advance contiguous before counting
		// another empty streak (live: tip+1 free, empty_claim_streak climbed while Put lag).
		if holeOnly && lowMissing >= 0 && bs != nil {
			bs.extendContiguousIfNextStored()
			if c := bs.ContiguousRawHeight(); c >= lowMissing {
				s.mu.Lock()
				s.emptyClaimStreak = 0
				s.idleFull = false
				s.signalHoleReclaimLocked()
				s.mu.Unlock()
				return empty, false
			}
		}
		s.mu.Lock()
		s.emptyClaimStreak++
		streak := s.emptyClaimStreak
		hole := lowMissing
		s.recomputeSyncCursorLocked(j, rs, bs.ContiguousRawHeight(), tip, bs.chainNet(), ConnectFrontierHeight(bs), bs)
		s.persistCheckpointLocked()
		if streak >= 3 && hole >= 0 {
			s.noteIBDIncidentLocked(hole, "", "missing", "", "empty_claim_retry")
		}
		s.mu.Unlock()
		return empty, false
	}
	s.mu.Lock()
	s.emptyClaimStreak = 0
	s.mu.Unlock()
	probeStart = claim.lo
	for attempt := 0; attempt < workers; attempt++ {
		if attempt > 0 {
			s.mu.Lock()
			_, holeBusy = s.inFlight[lowMissing]
			s.mu.Unlock()
			if useChunks || (bs != nil && BodiesBehindHeaders(bs) && !holeOnly) {
				claim = s.pickParallelChunkClaim(bs, j, rs, workerID, workers, batchCap, lowMissing, probeStart, stripeTip, downloadTip)
			} else {
				// Shared Core window: after a race, walk the full frontier again for free heights
				// instead of retrying the first (now fully claimed) scrap range.
				retryLo, retryHi := lowMissing, stripeTip
				retryProbe := lowMissing
				if !s.mayClaimContiguousHole(bs, workerID, workers, lowMissing, holeBusy) && lowMissing >= 0 {
					if holeBusy {
						retryLo = lowMissing + 1
						retryProbe = lowMissing + 1
					}
				}
				if retryLo > retryHi {
					return empty, false
				}
				claim = s.planClaimRange(bs, j, rs, retryProbe, retryLo, retryHi, downloadTip, lowMissing, workerID, workers)
			}
			if len(claim.heights) == 0 {
				return empty, false
			}
		}
		s.mu.Lock()
		var keptH []int64
		var keptHash [][32]byte
		for i, h := range claim.heights {
			if _, busy := s.inFlight[h]; busy {
				// Contiguous hole / holeRace band: allow extra lanes to race (MemeBlocks).
				holeBand := lowMissing >= 0 && h >= lowMissing && h < lowMissing+int64(holeRace)
				if (h == lowMissing || holeBand) && s.frontierClaimCountLocked(h) < s.maxFrontierClaimPeersLocked(bs) &&
					!s.laneClaimsFrontierLocked(h, workerID) {
					keptH = append(keptH, h)
					keptHash = append(keptHash, claim.hashes[i])
					s.noteFrontierClaimLocked(h, workerID)
					// Keep the original request time. Refreshing it every holeRaceWait
					// made an abandoned hole look freshly requested, so the 8s expiry
					// never fired and no other peer wrote getdata.
				}
				continue
			}
			keptH = append(keptH, h)
			keptHash = append(keptHash, claim.hashes[i])
		}
		claim.heights = keptH
		claim.hashes = keptHash
		if len(claim.heights) == 0 {
			s.mu.Unlock()
			continue
		}
		for i, h := range claim.heights {
			if _, busy := s.inFlight[h]; busy {
				continue // already recorded as frontier extra / reassigned
			}
			s.noteInFlightLocked(h, claim.hashes[i], workerID)
		}
		s.noteBatchDownloadStartLocked(workerID)
		claim.lo = claim.heights[0]
		claim.hi = claim.heights[len(claim.heights)-1]
		peer := ""
		if s.laneAddr != nil {
			peer = s.laneAddr[workerID]
		}
		if lowMissing >= 0 && claim.lo <= lowMissing && lowMissing <= claim.hi {
			s.noteIBDIncidentLocked(lowMissing, "", "in_flight", peer, "getdata_hole")
		}
		s.mu.Unlock()
		return claim, true
	}
	return empty, false
}

func (s *progressiveRawState) laneHoldsFrontier(bs *BlockStoreCtx, lane int) bool {
	if s == nil || bs == nil || lane < 0 {
		return false
	}
	cont := bs.ContiguousRawHeight()
	frontier := cont + 1
	if cont < 0 {
		frontier = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureBodyLeasesLocked()
	lease := s.bodyLeases[frontier]
	if lease == nil {
		return false
	}
	return lease.ownerLane == lane
}

func (s *progressiveRawState) inFlightCountForLaneLocked(lane int) int {
	s.ensureBodyLeasesLocked()
	n := 0
	for _, lease := range s.bodyLeases {
		if lease != nil && lease.ownerLane == lane {
			n++
		}
	}
	return n
}

// pruneHeightPeerMissLocked drops expired miss entries. Caller must hold s.mu.
func (s *progressiveRawState) pruneHeightPeerMissLocked(now time.Time) {
	if s == nil || s.heightPeerMiss == nil {
		return
	}
	for h, peers := range s.heightPeerMiss {
		for peer, until := range peers {
			if now.After(until) {
				delete(peers, peer)
			}
		}
		if len(peers) == 0 {
			delete(s.heightPeerMiss, h)
		}
	}
}

// noteHeightPeerMissLocked records that peer failed height h until now+TTL. Caller must hold s.mu.
func (s *progressiveRawState) noteHeightPeerMissLocked(h int64, peer string) {
	if s == nil || h < 0 || peer == "" {
		return
	}
	if s.heightPeerMiss == nil {
		s.heightPeerMiss = make(map[int64]map[string]time.Time)
	}
	peers := s.heightPeerMiss[h]
	if peers == nil {
		peers = make(map[string]time.Time)
		s.heightPeerMiss[h] = peers
	}
	peers[peer] = time.Now().Add(heightPeerMissTTL)
}

// peerMissedHeightLocked reports whether peer still has an active miss for height h.
// Caller must hold s.mu.
func (s *progressiveRawState) peerMissedHeightLocked(h int64, peer string) bool {
	if s == nil || h < 0 || peer == "" || s.heightPeerMiss == nil {
		return false
	}
	peers := s.heightPeerMiss[h]
	if peers == nil {
		return false
	}
	until, ok := peers[peer]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(peers, peer)
		if len(peers) == 0 {
			delete(s.heightPeerMiss, h)
		}
		return false
	}
	return true
}

// fetchErrIndicatesHeightMiss reports a true inventory miss (peer said notfound / incomplete).
// Do NOT treat TCP resets, wsasend aborts, or generic "timeout" strings as height misses -
// that poisoned heightPeerMiss for 2 minutes after connection blips and left the hole empty.
func fetchErrIndicatesHeightMiss(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "wsasend") || strings.Contains(s, "wsarecv") ||
		strings.Contains(s, "connection reset") || strings.Contains(s, "broken pipe") ||
		strings.Contains(s, "forcibly closed") || strings.Contains(s, "aborted") {
		return false
	}
	return strings.Contains(s, "notfound") ||
		strings.Contains(s, "batch incomplete")
}

func (s *progressiveRawState) releaseInFlightHeight(h int64) {
	if s == nil || h < 0 {
		return
	}
	s.mu.Lock()
	s.clearInFlightHeightLocked(h)
	s.mu.Unlock()
}

func mergeRawBatchClaims(base rawBatchClaim, extra []rawBatchClaim) rawBatchClaim {
	for _, e := range extra {
		if len(e.heights) == 0 {
			continue
		}
		base.heights = append(base.heights, e.heights...)
		base.hashes = append(base.hashes, e.hashes...)
		if e.hi > base.hi {
			base.hi = e.hi
		}
	}
	return base
}

// planClaimRange selects missing heights. It takes progressiveRawState.mu once to read
// in-flight state into a flat window, then scans without the lock and without mutating
// in-flight maps.
func (s *progressiveRawState) planClaimRange(bs *BlockStoreCtx, j *store.HeaderJournal, rs *store.RawBlockStore, probeStart, rangeLo, rangeHi, tip, lowMissing int64, workerID, workers int) rawBatchClaim {
	var claim rawBatchClaim
	if probeStart < rangeLo {
		probeStart = rangeLo
	}
	if workers < 1 {
		workers = 1
	}
	if j == nil {
		return claim
	}
	batchCap := s.peerInFlightBudget(bs, workerID)
	if batchCap < 1 {
		batchCap = EffectiveProgressiveBatchSizeForIBD(bs, workers)
	}
	cont := int64(-2)
	if bs != nil {
		cont = bs.ContiguousRawHeight()
	}
	contSkip := cont
	// If cont==0 but genesis raw is missing, treat cont as unknown so we
	// still allow claiming height 0.
	if contSkip == 0 && rs != nil {
		if genHash, err := j.HashAt(0); err == nil {
			if !rs.Has(genHash) {
				contSkip = -1
			}
		}
	}
	if contSkip >= 0 && probeStart <= contSkip {
		probeStart = contSkip + 1
	}

	missPeer := ""
	var peerMiss map[int64]time.Time
	now := time.Now()
	scanHi := rangeHi
	if tip < scanHi {
		scanHi = tip
	}
	s.mu.Lock()
	s.maybeExpireStaleInFlightLocked(contSkip)
	s.pruneHeightPeerMissLocked(now)
	if s.laneAddr != nil {
		missPeer = s.laneAddr[workerID]
	}
	if missPeer != "" && s.heightPeerMiss != nil {
		peerMiss = make(map[int64]time.Time)
		for h, peers := range s.heightPeerMiss {
			if until, ok := peers[missPeer]; ok && !now.After(until) {
				peerMiss[h] = until
			}
		}
	}
	inFlight, scanHi := s.snapshotInFlightWindowLocked(probeStart, scanHi, workerID)
	s.mu.Unlock()
	if rangeHi > scanHi {
		rangeHi = scanHi
	}

	laneInflight := inFlight.laneCount()
	if laneInflight >= batchCap {
		return claim
	}
	maxNew := batchCap - laneInflight
	if bs != nil && BodiesBehindHeaders(bs) && maxNew > ibdGetDataBatch {
		maxNew = ibdGetDataBatch
	}
	// Near tip only: keep getdata small around the hole. Deep body IBD must fill the full
	// MemeBlocks window (batchCap across [tip+1, tip+4096]) - collapsing rangeHi to holeCap
	// left every assist peer racing ~128 busy heights and returning empty claims.
	if lowMissing >= 0 && rangeLo <= lowMissing && lowMissing <= rangeHi && bs != nil &&
		shouldFillContiguousFrontierFirst(bs, lowMissing) && !BodiesBehindHeaders(bs) {
		holeCap := s.holeFillBatchSize(lowMissing, batchCap)
		if maxNew > holeCap {
			maxNew = holeCap
		}
		capHi := lowMissing + int64(holeCap) - 1
		if rangeHi > capHi {
			rangeHi = capHi
		}
	}
	skipDisk := shouldSkipDiskBodyProbe(bs)
	// During download-first IBD skip HasStoredBody Stat. Still skip RAM/locator-present
	// bodies so lanes do not burn the window re-fetching orphans already on disk.
	walkCap := maxNew * 2
	if skipDisk {
		walkCap = int(rangeHi - probeStart + 1)
		if walkCap < maxNew {
			walkCap = maxNew
		}
		if walkCap > 8192 {
			walkCap = 8192
		}
	} else {
		if walkCap < 64 {
			walkCap = 64
		}
		if walkCap > 512 {
			walkCap = 512
		}
	}
	scanned := 0
	for probe := probeStart; probe <= rangeHi && probe <= tip && len(claim.heights) < maxNew; probe++ {
		if contSkip >= 0 && probe <= contSkip {
			continue
		}
		if until, ok := peerMiss[probe]; ok && !now.After(until) {
			continue
		}
		if inFlight.busy(probe) {
			// MemeBlocks hole race: near-hole heights may be re-claimed after holeRaceWait.
			hole := contSkip >= 0 && probe <= contSkip+int64(holeRace)
			wait := aheadInFlightTimeout
			if hole {
				wait = holeRaceWait
			}
			if at, ok := inFlight.claimedAt(probe); ok && now.Sub(at) < wait {
				continue
			}
			if !hole && (probe != lowMissing || !s.mayClaimContiguousHole(bs, workerID, workers, lowMissing, inFlight.busy(lowMissing))) {
				continue
			}
			// Fall through: include the height again for a racing peer.
		}
		scanned++
		if scanned > walkCap {
			break
		}
		hash, err := j.HashAt(probe)
		if err != nil {
			return claim
		}
		if bs != nil && bs.DownloadStageHas(probe) {
			if contSkip >= 0 && probe == contSkip+1 {
				bs.kickDownloadDrain()
			}
			continue
		}
		if rs != nil {
			net := chain.MainnetDogecoin
			if bs != nil {
				net = bs.chainNet()
			}
			minB := store.MinRawBlockBytes(net, probe)
			skipStored := false
			if skipDisk {
				// Contiguous tip+1: NEVER trust LikelyHasBody (stale locator / stub freezes IBD).
				if contSkip >= 0 && probe == contSkip+1 {
					skipStored = rs.HasStoredBody(hash, minB)
				}
				// Ahead during download-first: do not skip via LikelyHasBody. Write-behind
				// and locators for already-fetched ahead heights collapsed every claim to
				// a 1-block hole getdata (~12 blk/s live vs MemeBlocks 128-wide pipe).
				// fetchAndStoreRawBlocksBatch drops hashes that are already present.
			} else {
				skipStored = rs.HasStoredBody(hash, minB)
			}
			if skipStored {
				// Body already on disk at the hole: advance coverage instead of permanently
				// skipping tip+1 while contiguous stays stale (empty claims forever).
				if contSkip >= 0 && probe == contSkip+1 && bs != nil {
					bs.extendContiguousIfNextStored()
					contSkip = bs.ContiguousRawHeight()
				}
				continue
			}
		}
		claim.heights = append(claim.heights, probe)
		claim.hashes = append(claim.hashes, hash)
	}
	if len(claim.heights) > 0 {
		claim.lo = claim.heights[0]
		claim.hi = claim.heights[len(claim.heights)-1]
	}
	return claim
}

// scanClaimRange claims a contiguous batch of missing heights within [rangeLo, rangeHi].
func (s *progressiveRawState) scanClaimRange(bs *BlockStoreCtx, j *store.HeaderJournal, rs *store.RawBlockStore, probeStart, rangeLo, rangeHi, tip, lowMissing int64, workerID, workers int) rawBatchClaim {
	claim := s.planClaimRange(bs, j, rs, probeStart, rangeLo, rangeHi, tip, lowMissing, workerID, workers)
	for i, h := range claim.heights {
		s.noteInFlightLocked(h, claim.hashes[i], workerID)
	}
	return claim
}

// finishBatch releases in-flight heights and updates sync cursor after a getdata batch completes.
func (s *progressiveRawState) finishBatch(bs *BlockStoreCtx, claim rawBatchClaim, stored int, fetchErr error) (fetched bool) {
	if bs == nil || bs.Journal == nil || bs.Raw == nil || len(claim.heights) == 0 {
		return stored > 0
	}
	j := bs.Journal
	rs := bs.Raw
	lane := -1
	missPeer := ""
	s.mu.Lock()
	if len(claim.heights) > 0 && s.inFlightLane != nil {
		if l, ok := s.inFlightLane[claim.heights[0]]; ok {
			lane = l
		}
	}
	if lane >= 0 && s.laneAddr != nil {
		missPeer = s.laneAddr[lane]
	}
	for _, h := range claim.heights {
		s.clearInFlightHeightLocked(h)
	}
	if lane >= 0 {
		s.clearLaneDownloadIfIdleLocked(lane)
	}
	// Failed/empty batch frees tip+1: wake other assist lanes immediately. Without this,
	// peers waited on HoleReclaimWaitCh until the 8s orphan timer (live: notfound → minutes
	// of ahead=0 / inflight=false while pumps slept).
	if stored == 0 {
		s.idleFull = false
		s.signalHoleReclaimLocked()
	}
	s.mu.Unlock()

	noteMiss := missPeer != "" && (fetchErrIndicatesHeightMiss(fetchErr) || stored < len(claim.heights))
	if noteMiss {
		net := bs.chainNet()
		hole := int64(-1)
		if bs != nil {
			if c := bs.ContiguousRawHeight(); c >= 0 {
				hole = c + 1
			} else {
				hole = 0
			}
		}
		s.mu.Lock()
		for _, h := range claim.heights {
			if store.HasStoredBodyAtHeight(j, rs, h, net) {
				continue
			}
			// Never poison tip+1 peer-miss from a mixed ahead batch failure -
			// that forced the peer onto ahead-only stripes while the hole starved.
			if hole >= 0 && h == hole && len(claim.heights) > 1 {
				hasAhead := false
				for _, hh := range claim.heights {
					if hh > hole {
						hasAhead = true
						break
					}
				}
				if hasAhead {
					continue
				}
			}
			s.noteHeightPeerMissLocked(h, missPeer)
			s.noteIBDIncidentLocked(h, "", "notfound", missPeer, "peer_miss_ttl")
		}
		s.mu.Unlock()
	}

	tip, err := j.TipHeight()
	if err != nil {
		return stored > 0
	}
	cont := bs.ContiguousRawHeight()
	connect := stored > 0
	if bs.utxoAheadOfStoredBodies() {
		if after := rampReplayContiguousFromDiskBounded(bs, 4); after > cont {
			cont = after
			connect = true
		}
	}
	// Disk body probes outside s.mu, always. Probing under the claim lock serialized
	// every download lane behind locator/disk I/O and stuck RPC snapshot callers.
	var filledHeights []int64
	if stored > 0 && !shouldSkipDiskBodyProbe(bs) {
		net := bs.chainNet()
		for _, h := range claim.heights {
			if store.HasStoredBodyAtHeight(j, rs, h, net) {
				filledHeights = append(filledHeights, h)
			}
		}
	}
	s.mu.Lock()
	s.recomputeSyncCursorLocked(j, rs, cont, tip, bs.chainNet(), ConnectFrontierHeight(bs), bs)
	s.persistCheckpointLocked()
	if stored > 0 {
		s.noteBlocksStoredLocked(stored)
		s.stallingSince = time.Time{}
		for _, h := range filledHeights {
			s.noteIBDIncidentLocked(h, "", "filled", missPeer, "stored_body")
		}
	}
	if fetchErr != nil && stored == 0 && missPeer != "" {
		for _, h := range claim.heights {
			s.noteIBDIncidentLocked(h, "", "timeout", missPeer, "batch_failed")
		}
	}
	s.noteContiguousTipLocked(cont)
	s.mu.Unlock()
	if connect {
		if ShouldFreezeSecondaryWorkDuringBodyIBD(bs) || ShouldDeferConnectForHeaderCatchUp(bs) {
			// Phase 1: bodies only - never SyncUtxoCache / FlushDeferredConnect on the download lane.
		} else {
			bs.FlushDeferredConnect()
			if bs.Utxo != nil && shouldPostBatchInlineConnect(bs) {
				if err := bs.SyncUtxoCache(); err != nil {
					applog.Line("utxo", "post-batch sync: "+err.Error())
				}
			}
			if cont := bs.ContiguousRawHeight(); cont >= 0 {
				if fn := bs.onContiguousAdvance; fn != nil {
					fn(cont)
				}
			}
		}
	}
	if fetchErr != nil && shouldRotatePeerForStubBlock(fetchErr) && bs != nil {
		removed := 0
		lowest := int64(-1)
		for _, h := range claim.heights {
			if ok, err := bs.purgeUnreadableBodyAtHeight(h); err != nil {
				applog.Line("block", "stub purge: "+err.Error())
			} else if ok {
				removed++
				if lowest < 0 || h < lowest {
					lowest = h
				}
				s.noteIBDIncident(h, "", "corrupt_purged", missPeer, "purge_undersized_refetch")
			}
		}
		if removed > 0 {
			applog.Line("block", fmt.Sprintf("stub purge: removed %d undersized raw block(s) from batch after failed getdata", removed))
			if bs.utxoAheadOfStoredBodies() {
				if lowest >= 0 {
					bs.shrinkContiguousTipAfterBodyRemoved(lowest)
				}
			} else {
				bs.RevalidateContiguousTip()
			}
		}
	}
	if fetchErr != nil && stored == 0 {
		return false
	}
	return stored > 0
}

// tryFetchOneMissing claims a batch, downloads it, and releases the claim.
// Returns the number of blocks stored (0 if none claimed).
func (s *progressiveRawState) tryFetchOneMissing(ctx context.Context, w *MsgWriter, p chain.Params, bs *BlockStoreCtx, workerID int, scorer *BlockPeerScorer) (stored int, err error) {
	return s.tryFetchMissingBatches(ctx, w, p, bs, workerID, 1, scorer, nil)
}

// tryFetchMissingBatches runs up to maxBatches progressive getdata rounds (Core interleaves during header wait).
func (s *progressiveRawState) tryFetchMissingBatches(ctx context.Context, w *MsgWriter, p chain.Params, bs *BlockStoreCtx, workerID, maxBatches int, scorer *BlockPeerScorer, book *AddrBook) (stored int, err error) {
	if BlockDownloadDeferredForHeaders(bs) {
		return 0, nil
	}
	if maxBatches < 1 {
		maxBatches = 1
	}
	if workerID < 0 {
		return 0, nil
	}
	s.ensureBodyDownloadArmed(bs)
	var total int
	var lastErr error
	s.releaseOrphanInFlight()
	for batch := 0; batch < maxBatches; batch++ {
		// Contiguous can advance under other lanes while this lane still holds an old
		// activeBatch on heights that are now behind tip. Release those claims and cancel
		// the hung slot so tip+1 is claimable (live: 31 inFlight all < hole, ahead=0).
		if freed, canceled := s.unstickStaleBelowContiguous(bs); freed > 0 || canceled > 0 {
			s.mu.Lock()
			logIt := s.lastUnstickCancelLog.IsZero() || time.Since(s.lastUnstickCancelLog) >= orphanHoleReclaimLogMin
			if logIt {
				s.lastUnstickCancelLog = time.Now()
			}
			s.mu.Unlock()
			if logIt {
				applog.Line("block", fmt.Sprintf("released %d stale below-contiguous in-flight height(s); canceled %d hung batch slot(s)", freed, canceled))
			}
		}
		if w != nil && w.PeerAddr != "" {
			s.noteLanePeer(workerID, w.PeerAddr)
		}
		if scorer != nil {
			if stallPeer, stalled := s.maybePenalizeStallingPeer(bs, scorer, book); stalled {
				// Soft-stall frees the hole for another lane (stallPeer==""). Hard-stall
				// disconnects only the peer that held the frontier - other lanes must keep
				// downloading ahead / reclaim the hole instead of suiciding.
				if stallPeer != "" {
					self := ""
					if w != nil {
						self = w.PeerAddr
					}
					if self != "" && self == stallPeer {
						return total, blockStallError(stallPeer)
					}
					// Observer lane: hole was released or another peer will disconnect; continue.
					continue
				}
				continue
			}
			if timeoutPeer, timedOut := s.maybePenalizeDownloadTimeout(bs, scorer, book, workerID); timedOut {
				return total, blockDownloadTimeoutError(timeoutPeer)
			}
		}
		// Only clear a truly hung empty slot. Canceling whenever inFlight was briefly
		// empty aborted productive getdata between pipeline waves and after the last
		// OnStored before endBatch (live: ahead=0, empty_claim_streak hundreds).
		if s.laneHasActiveBatch(workerID) && !s.laneHasInFlight(workerID) {
			if s.laneActiveBatchHung(bs, workerID) {
				s.cancelLaneActiveBatch(workerID)
			} else {
				break
			}
		}
		if s.laneHasActiveBatch(workerID) {
			break
		}
		lanes := s.syncWorkerCount()
		// Always apply a hard deadline. Deep IBD used to pass timeout=0 (cancel-only ctx),
		// which let silent peers hold activeBatch for the full ProgressDownloadTimeout window
		// and block startBatch on that lane until the peer disconnected.
		s.mu.Lock()
		batchTimeout := s.effectiveLaneDownloadTimeoutLocked(bs, lanes, workerID)
		s.mu.Unlock()
		if batchTimeout <= 0 {
			batchTimeout = bodyIBDBlockDownloadTimeout
		}
		var batchCtx context.Context
		var endBatch func()
		var started bool
		// Never cancel an in-flight getdata to "overlap" - that aborted the TCP pipe
		// (MemeBlocks keeps one read loop and refills). Refill hooks top up the pipe.
		batchCtx, endBatch, started = s.startBatch(workerID, ctx, batchTimeout)
		if !started {
			break
		}
		stopWatch := func() {}
		if scorer != nil {
			stopWatch = s.watchFrontierStall(batchCtx, bs, scorer, book, workerID)
		}
		claim, ok := s.claimBatch(bs, workerID)
		if !ok {
			stopWatch()
			endBatch()
			break
		}
		if s.syncWorkers > 1 {
			applog.Debug("block", fmt.Sprintf("progressive getdata heights %d..%d (%d block(s), lane %d/%d)", claim.lo, claim.hi, len(claim.hashes), workerID, s.syncWorkers))
		} else {
			applog.Debug("block", fmt.Sprintf("progressive getdata heights %d..%d (%d block(s))", claim.lo, claim.hi, len(claim.hashes)))
		}
		NoteBlockGetdata(claim.lo, claim.hi, workerID)
		var extra []rawBatchClaim
		var hooks *getdataBatchHooks
		if shouldPipelineGetData(bs) {
			budget := s.peerInFlightBudget(bs, workerID)
			peerAddr := ""
			if w != nil {
				peerAddr = w.PeerAddr
			}
			hooks = &getdataBatchHooks{
				RefillBelow: budget,
				ProgressDownloadTimeout: func() time.Duration {
					s.mu.Lock()
					defer s.mu.Unlock()
					return s.effectiveLaneDownloadTimeoutLocked(bs, lanes, workerID)
				},
				OnStored: func(h int64) {
					s.releaseInFlightHeight(h)
					s.mu.Lock()
					s.noteLaneBlockReceivedLocked(workerID)
					s.mu.Unlock()
					if scorer != nil && peerAddr != "" {
						scorer.NoteBlocksDelivered(peerAddr, 1)
					}
				},
				Refill: func(pending int) ([][32]byte, []int64) {
					b := s.peerInFlightBudget(bs, workerID)
					if !shouldRefillGetDataAt(pending, b) {
						return nil, nil
					}
					more, ok := s.claimBatch(bs, workerID)
					if !ok || len(more.heights) == 0 {
						return nil, nil
					}
					extra = append(extra, more)
					NoteBlockGetdata(more.lo, more.hi, workerID)
					return more.hashes, more.heights
				},
			}
		}
		n, ferr := fetchAndStoreRawBlocksBatch(batchCtx, w, p, claim.hashes, claim.heights, bs, lanes, hooks)
		stopWatch()
		endBatch()
		claim = mergeRawBatchClaims(claim, extra)
		if n > 0 {
			s.mu.Lock()
			if hooks == nil {
				s.noteLaneBlocksDeliveredLocked(workerID, n)
			}
			s.noteLaneDownloadProgressLocked(workerID)
			s.mu.Unlock()
			if hooks == nil && scorer != nil && w != nil && w.PeerAddr != "" {
				scorer.NoteBlocksDelivered(w.PeerAddr, n)
			}
		}
		if ferr != nil && (errors.Is(ferr, context.Canceled) || errors.Is(ferr, context.DeadlineExceeded)) {
			s.mu.Lock()
			stallPeer := s.lastStallPeer
			stallAt := s.lastStallAt
			s.mu.Unlock()
			if !stallAt.IsZero() && time.Since(stallAt) < 3*time.Second {
				s.finishBatch(bs, claim, n, ferr)
				return total + n, blockStallError(stallPeer)
			}
		}
		if ferr != nil && n == 0 {
			peer := ""
			if w != nil {
				peer = w.PeerAddr
			}
			applog.Line("block", fmt.Sprintf("progressive getdata heights %d..%d failed on %s: %v", claim.lo, claim.hi, peer, ferr))
			if shouldRotatePeerForStubBlock(ferr) && peer != "" {
				penalizeStubBlockPeer(scorer, book, peer)
			} else if peer != "" && scorer != nil && shouldRotatePeerForForwardIBDFetch(ferr, claim.lo) {
				penalizeBlockPeer(scorer, book, peer, true)
			}
		}
		if s.finishBatch(bs, claim, n, ferr) {
			total += n
			lastErr = ferr
		}
		if n <= 0 {
			if ferr != nil {
				lastErr = ferr
			}
			break
		}
	}
	return total, lastErr
}

// maybeRepairTxIndex runs an idempotent tx index rebuild when the index lags raw blocks or sampled parent lookups are missing.
func maybeRepairTxIndex(chainDir string, bs *BlockStoreCtx, minRawBlocks int) {
	if chainDir == "" || minRawBlocks <= 0 {
		return
	}
	// A full reindex reads every stored block and writes one file per transaction.
	// That saturated disk and GC while chainActive was still a million blocks behind,
	// which is the opposite of Core: Core indexes with the connect loop, and only
	// after the spendable chain is current. The catch-up worker fills the index then.
	if ShouldDeferTxIndexOnPut(bs) {
		applog.Line("block", "tx index repair deferred until chainActive catches the stored blocks")
		return
	}
	if bs != nil && bs.Journal != nil && bs.Raw != nil && bs.TxIndex != nil {
		through := int64(-1)
		if bs.Utxo != nil {
			through = bs.Utxo.TipHeight()
		}
		if through < 0 {
			through = bs.ContiguousRawHeight()
		}
		if through >= 0 {
			rep, ran, err := store.RepairTxIndexIfSparse(chainDir, bs.Journal, bs.Raw, bs.TxIndex, bs.chainNet(), through, txIndexSparseSampleStep(through), minRawBlocks)
			if err != nil {
				applog.Line("block", "tx index sparse repair: "+err.Error())
			} else if ran {
				applog.Line("block", fmt.Sprintf("tx index sparse repair: re-indexed %d block(s), %d tx file(s) (sampled through height %d)", rep.BlocksIndexed, rep.TxFiles, through))
				return
			}
		}
		rep, ran, err := store.RepairTxIndexIfLagWithStore(chainDir, bs.Raw, bs.TxIndex, nil, minRawBlocks)
		if err != nil {
			applog.Line("block", "tx index repair: "+err.Error())
			return
		}
		if ran {
			applog.Line("block", fmt.Sprintf("tx index repair: re-indexed %d block(s), %d tx file(s)", rep.BlocksIndexed, rep.TxFiles))
		}
		return
	}
	rep, ran, err := store.RepairTxIndexIfLag(chainDir, minRawBlocks)
	if err != nil {
		applog.Line("block", "tx index repair: "+err.Error())
		return
	}
	if ran {
		applog.Line("block", fmt.Sprintf("tx index repair: re-indexed %d block(s), %d tx file(s)", rep.BlocksIndexed, rep.TxFiles))
	}
}

// txIndexSparseMaxSamples bounds one sparse check. A fixed step of 128 read
// about 50k mainnet blocks and probed every txid and parent in each, every
// 15 minutes, which kept the index cache thrashing and GC busy.
const txIndexSparseMaxSamples = 512

func txIndexSparseSampleStep(through int64) int64 {
	step := int64(128)
	if s := through / txIndexSparseMaxSamples; s > step {
		step = s
	}
	return step
}

// maybeUpgradeLegacyTxIndex rewrites 36-byte tx index files to v2 (embedded tx raw) in small batches.
func maybeUpgradeLegacyTxIndex(chainDir string, bs *BlockStoreCtx, batch int) {
	if batch <= 0 {
		return
	}
	if ShouldDeferTxIndexOnPut(bs) {
		return
	}
	if bs != nil && bs.TxIndex != nil && bs.Raw != nil {
		upgraded, err := bs.TxIndex.UpgradeLegacyEntries(bs.Raw, batch)
		if err != nil {
			applog.Line("block", "tx index v2 upgrade: "+err.Error())
			return
		}
		if upgraded > 0 {
			legacy, _, _ := bs.TxIndex.FormatStats()
			applog.Line("block", fmt.Sprintf("tx index v2 upgrade: %d file(s) upgraded (%d legacy remaining)", upgraded, legacy))
		}
		return
	}
	if chainDir == "" {
		return
	}
	upgraded, remaining, err := store.UpgradeLegacyTxIndexBatch(chainDir, batch)
	if err != nil {
		applog.Line("block", "tx index v2 upgrade: "+err.Error())
		return
	}
	if upgraded > 0 {
		applog.Line("block", fmt.Sprintf("tx index v2 upgrade: %d file(s) upgraded (%d legacy remaining)", upgraded, remaining))
	}
}

const txIndexRepairMinRawBlocks = 32
const txIndexLegacyUpgradeBatch = 256

// snapshot returns a copy of sync coordinator state for RPC / dashboard.
func (s *progressiveRawState) snapshot() map[string]interface{} {
	s.mu.Lock()
	out := s.snapshotLocked()
	s.mu.Unlock()
	s.storeUISnap(out)
	return out
}

// snapshotForUI prefers a non-blocking read so /api/live never waits on claimBatch locks.
// Falls back to the last cached progress map when the download mutex is busy.
func (s *progressiveRawState) snapshotForUI() map[string]interface{} {
	if s == nil {
		return map[string]interface{}{}
	}
	if s.mu.TryLock() {
		out := s.snapshotLocked()
		s.mu.Unlock()
		s.storeUISnap(out)
		return out
	}
	if cached := s.cachedUISnap(); cached != nil {
		return cached
	}
	// Never spawn a blocking snapshot goroutine here - timeouts left orphaned Lock holders
	// that starved claimBatch while the WebUI stayed open.
	return map[string]interface{}{}
}

func (s *progressiveRawState) storeUISnap(out map[string]interface{}) {
	if s == nil || out == nil {
		return
	}
	cp := cloneStringInterfaceMap(out)
	s.uiSnapMu.Lock()
	s.uiSnap = cp
	s.uiSnapMu.Unlock()
}

func (s *progressiveRawState) cachedUISnap() map[string]interface{} {
	if s == nil {
		return nil
	}
	s.uiSnapMu.RLock()
	defer s.uiSnapMu.RUnlock()
	if s.uiSnap == nil {
		return nil
	}
	return cloneStringInterfaceMap(s.uiSnap)
}

func cloneStringInterfaceMap(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return nil
	}
	out := make(map[string]interface{}, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (s *progressiveRawState) snapshotLocked() map[string]interface{} {
	out := map[string]interface{}{
		"next_probe_height":    s.nextProbe,
		"idle_full":            s.idleFull,
		"disk_pressure_paused": s.diskPressurePaused,
		"ram_pressure_level":   s.ramPressureLevel,
		"in_flight_batches":    len(s.inFlight),
		"blocks_in_flight":     len(s.inFlight),
		"last_header_tip":      s.lastTip,
		"sync_workers":         s.syncWorkers,
		"blocks_stored_ibd":    s.blocksStoredIBD,
	}
	if !s.ibdStarted.IsZero() {
		elapsed := time.Since(s.ibdStarted)
		out["ibd_elapsed_sec"] = int64(elapsed.Seconds())
		lifetimeBPM := float64(0)
		if elapsed >= time.Minute && s.blocksStoredIBD > 0 {
			lifetimeBPM = float64(s.blocksStoredIBD) / elapsed.Minutes()
			out["blocks_per_minute_lifetime"] = lifetimeBPM
		}
		// Prefer recent-window rate so stalls early in IBD do not dilute the live dashboard number.
		if recent := s.recentBlocksPerMinuteLocked(); recent > 0 {
			out["blocks_per_minute"] = recent
		} else if lifetimeBPM > 0 {
			out["blocks_per_minute"] = lifetimeBPM
		}
		if contigRate := s.recentContiguousBlocksPerMinuteLocked(); contigRate > 0 {
			out["contiguous_blocks_per_minute"] = contigRate
		}
	}
	out["empty_claim_streak"] = s.emptyClaimStreak
	if len(s.ibdIncidents) > 0 {
		open := 0
		for _, inc := range s.ibdIncidents {
			if inc.FilledAt == 0 {
				open++
			}
		}
		out["ibd_incidents_open"] = open
		out["ibd_incidents_ring"] = len(s.ibdIncidents)
	}
	if !s.lastStoredAt.IsZero() {
		out["last_block_stored_at"] = s.lastStoredAt.Unix()
	}
	if !s.lastContigAdvanceAt.IsZero() {
		out["last_contiguous_advance_at"] = s.lastContigAdvanceAt.Unix()
	}
	if hdrRate := RecentHeadersPerMinute(); hdrRate > 0 {
		out["headers_per_minute"] = hdrRate
	}
	lanes := s.syncWorkers
	if lanes < 1 {
		lanes = 1
	}
	if lanes > maxBlockAssistWorkers+1 {
		lanes = maxBlockAssistWorkers + 1
	}
	// Always report the effective body-IBD cap (5m), not Core's uncapped nCalculatedDlWindow
	// which grows to 3600s with 25 lanes and made the dock look like downloads never time out.
	dl := EffectiveBlockDownloadTimeout(nil, lanes)
	if dl > bodyIBDBlockDownloadTimeout || dl <= 0 {
		dl = bodyIBDBlockDownloadTimeout
	}
	out["block_download_timeout_sec"] = int64(dl.Seconds())
	curStall := s.currentBlockStallingTimeoutLocked()
	out["block_stalling_timeout_sec"] = int64(curStall.Seconds())
	out["block_stalling_timeout_default_sec"] = int64(blockStallingTimeoutDefault.Seconds())
	out["block_stalling_timeout_max_sec"] = int64(blockStallingTimeoutMax.Seconds())
	out["block_stalling_timeout_body_ibd_sec"] = int64(blockStallingTimeoutMax.Seconds())
	out["block_stalling_timeout_body_ibd_early_sec"] = int64(blockStallingTimeoutDefault.Seconds())
	if !s.stallingSince.IsZero() {
		out["frontier_stalling_since"] = s.stallingSince.Unix()
	}
	if s.lastStallPeer != "" && !s.lastStallAt.IsZero() {
		out["last_block_stall_peer"] = s.lastStallPeer
		out["last_block_stall_at"] = s.lastStallAt.Unix()
	}
	if s.lastDownloadTimeoutPeer != "" && !s.lastDownloadTimeoutAt.IsZero() {
		out["last_block_download_timeout_peer"] = s.lastDownloadTimeoutPeer
		out["last_block_download_timeout_at"] = s.lastDownloadTimeoutAt.Unix()
	}
	out["max_blocks_in_transit_per_peer"] = ibdPeerInFlightMax
	if len(s.inFlightLane) > 0 {
		laneInflight := make(map[string]int)
		for _, lane := range s.inFlightLane {
			key := fmt.Sprintf("lane_%d", lane)
			if s.laneAddr != nil {
				if addr, ok := s.laneAddr[lane]; ok && addr != "" {
					key = addr
				}
			}
			laneInflight[key]++
		}
		out["lane_in_flight"] = laneInflight
	}
	if budgets := s.laneBudgetSnapshotLocked(nil); len(budgets) > 0 {
		out["lane_budget"] = budgets
	}
	return out
}
