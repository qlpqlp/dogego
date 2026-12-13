// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/binary"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/consensus"
	"dogego/rpc"
	"dogego/store"
	"dogego/wire"
)

// lastUnsolicitedTxIBDQuietUnixNano rate-limits deep-IBD unsolicited-tx quiet logs across peers.
var lastUnsolicitedTxIBDQuietUnixNano atomic.Int64

// IBD body download follows the MemeBlocks scheduler (proven on mainnet raw fill):
// fat getdata window, full per-peer pipe, hole race near contiguous+1, contiguous Put.
// Bodies still validate-then-write via RawBlockStore (full node); only the claim/pipe
// model is MemeBlocks-style. Near-tip / post-IBD keep Core-sized batches.
const (
	progressiveBatchSize    = 16 // near-tip / inv (Core MAX_BLOCKS_IN_TRANSIT_PER_PEER)
	progressiveBatchSizeMax = 32 // scaled cap near tip when several lanes share inv load
	// ibdGetDataBatch is one getdata send size during body IBD (MemeBlocks getdataBatch).
	ibdGetDataBatch = 128
	// Per-peer in-flight budgets.
	ibdPeerInFlightInitial   = 16 // near-tip / non-IBD start
	ibdPeerInFlightSlowFloor = 4  // hard-stall peer floor only
	ibdPeerInFlightSlow      = 8
	ibdPeerInFlightFast      = 64
	ibdPeerInFlightMax       = 256 // MemeBlocks peerInFlightMax during body IBD
	// minInFlightBlocks: refill getdata before the TCP pipe drains (MemeBlocks = 32).
	minInFlightBlocks   = 32
	tipBackfillDeferGap = 512
	blockDownloadWindow = 1024 // Core validation.h BLOCK_DOWNLOAD_WINDOW (near-tip floor)
	// maxIBDFetchWindow is the body-IBD ahead window (MemeBlocks downloadWindow = 4096).
	maxIBDFetchWindow = 4096
	// forwardIBDParallelWindow: deep body gap for connect deferral (use full IBD window).
	forwardIBDParallelWindow = maxIBDFetchWindow
	// holeRace is contiguous+1..+N where another peer may re-claim after holeRaceWait
	// (MemeBlocks holeRace = 16, wait = 250ms).
	holeRace     = 16
	holeRaceWait = 250 * time.Millisecond
	// Near-hole inflight expires faster than far-ahead (MemeBlocks holeTimeout / inflightTimeout).
	holeInFlightTimeout  = 8 * time.Second
	aheadInFlightTimeout = 20 * time.Second
	// asyncBodyClaimKeep is how long a getdata claim stays reserved when the
	// session does not block on that request. The relay loop reads one message
	// every 200ms, so the 8s hole timeout expired while the block was still
	// queued behind inv and ping. Every peer then asked for the same 16
	// heights again and almost no block bytes arrived.
	asyncBodyClaimKeep         = 45 * time.Second
	invBlockFetchFrontierSlack = 128 // defer inv getdata for blocks ahead of contiguous bodies during forward IBD
	headerCatchUpPeerLead      = 32  // peer within this many headers of local tip → defer header sync while bodies lag
	// headerFirstBodyResumeContig: already past this stored body height means
	// restart/mid-IBD (keep getdata). Below this is a fresh start.
	headerFirstBodyResumeContig   = 1024
	headerFirstPlausibleTipFloor  = 100_000
	headerFirstImplausibleFactor  = 2
	headerFirstImplausibleAbsLead = 1_000_000
	headersSyncRoundsBodiesLag    = 2 // max getheaders rounds when peer ≤ tip but bodies still behind
	minBlockAssistWorkers         = 3
	maxBlockAssistWorkers         = 24
	// ibdOptimizeOutboundFloor is the outbound budget used to size assist lanes when
	// ibd_optimize is on but maxoutbound is set low (common desktop misconfig: 6-8).
	// Assist dials its own sockets; raising this floor does not force PeerMgr relays
	// past the configured maxoutbound, but it does open the parallel getdata pipe.
	ibdOptimizeOutboundFloor = 16
	// Delivery EWMA window for raising/lowering per-peer in-flight budgets (near-tip only).
	ibdPeerDeliveryWindow = 20 * time.Second
	// softStallEscalateCount retained for compat; soft-stall path removed (Core hard-disconnect).
	softStallEscalateCount = 5
	// maxFrontierClaimPeers is how many lanes may getdata the contiguous hole at once.
	// MemeBlocks races any peer on the hole after holeRaceWait; keep this high so the
	// hole never stalls behind a single slow lane.
	maxFrontierClaimPeers = 32
	// ibdPeerByteCap limits estimated outstanding body bytes per peer near tip only.
	ibdPeerByteCap = 8 << 20
	// ibdManyPeersBudgetCap prefers more peers at moderate in-flight once the assist pool is fat (near tip).
	ibdManyPeersBudgetCap   = 128
	ibdManyPeersWorkerFloor = 12
	// ibdWriteBehindClaimPauseFrac collapses claims to holeRace when RAM staging is this full
	// (MemeBlocks stageN >= 85% → limit = bodyTip+holeRace). Disk write-behind must not trip this.
	ibdWriteBehindClaimPauseFrac = 0.85
	// MemeBlocks stallLoop: sample interval, contiguous stall duration, peer cooldown, silent getdata.
	ibdStallSampleInterval = 15 * time.Second
	ibdMaxStallDuration    = 45 * time.Second
	ibdGetdataStall        = 30 * time.Second
	ibdStallCooldown       = 2 * time.Minute
)

// EffectiveProgressiveBatchSize scales getdata batch size with parallel sync lanes (Core: more in-flight per peer when several links download).
func EffectiveProgressiveBatchSize(syncLanes int) int {
	n := progressiveBatchSize
	if syncLanes > 2 {
		n += (syncLanes - 2) * 8
	}
	if n > progressiveBatchSizeMax {
		return progressiveBatchSizeMax
	}
	if n < 16 {
		return 16
	}
	return n
}

// ShouldDeferTxIndexOnPut skips per-txid IndexBlock while bodies lag headers OR while
// chainActive is still behind the contiguous body tip. Indexing every ConnectBlock
// (file-per-txid) plus a fee-file rewrite held the live tip to about one block a
// minute, so the wallet bar stayed on "UTXO spendable verification" after history
// scan had already finished. The txindex worker fills the gap once connect lag is 0.
func ShouldDeferTxIndexOnPut(bs *BlockStoreCtx) bool {
	if ShouldDeferConnectForBodyDownload(bs) {
		return true
	}
	if bs != nil && bs.Utxo != nil && ConnectCatchUpLag(bs, bs.Utxo) > 1 {
		return true
	}
	return false
}

// ShouldDeferBodyDownloadUntilHeadersCaught holds getdata only until the local header
// journal leads stored bodies. Core pipelines getdata on the same peers that just
// replied headers; a peer that still has more headers does not wait out the header tip.
// Genesis with no header lead still waits for the first getheaders extension.
// Uses EffectiveContiguousForIBD so SoftSeed claiming the header tip without the tip
// body cannot freeze getdata (remain=0) while headers also look "caught".
func ShouldDeferBodyDownloadUntilHeadersCaught(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || bs.Raw == nil {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return true
	}
	cont := bs.EffectiveContiguousForIBD(-1)
	if cont < 0 {
		if tip >= headerFirstBodyResumeContig {
			return false
		}
		return true
	}
	return tip <= cont
}

// ArmHeaderCatchUpIfJournalBehind sets catch-up when header nTime is stale or stored
// bodies sit above the journal (a rewind leftover). Also clamps the body frontier so
// getdata does not treat orphaned files as the live tip.
func ArmHeaderCatchUpIfJournalBehind(j *store.HeaderJournal, bs *BlockStoreCtx, pending *atomic.Bool) bool {
	if j == nil || pending == nil {
		return false
	}
	armed := false
	// Stale nTime arms getheaders even when every handshake still says our height.
	// nStartingHeight does not advance after version; Core learns new tips from
	// inv/headers, not from that snapshot.
	if HeaderTipStaleNow(j) {
		pending.Store(true)
		armed = true
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 || bs == nil {
		return armed
	}
	cont := bs.ContiguousRawHeight()
	if cont > tip {
		bs.ClampContiguousToHeight(tip)
		pending.Store(true)
		armed = true
		applog.Line("headers", "stored bodies "+strconv.FormatInt(cont, 10)+" above header tip "+strconv.FormatInt(tip, 10)+" - clamped frontier and armed getheaders")
	}
	return armed
}

// ShouldRequestHeadersNow is true when getheaders must go out immediately (startup,
// mining tip-follow, unknown peer height, or any advertised lead).
func ShouldRequestHeadersNow(localTip int64, peerStart int32) bool {
	if peerStart <= 0 {
		return true
	}
	return int64(peerStart) > localTip
}

// ShouldRequestBodiesNow is true when a full node has headers that are not yet stored as bodies.
func ShouldRequestBodiesNow(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || bs.Raw == nil {
		return false
	}
	return !ShouldDeferBodyDownloadUntilHeadersCaught(bs)
}

// HeaderFetchUnattended is the live stuck state: catch-up is flagged but no dedicated
// peer and no background recovery are running, so latest headers are not being fetched.
func HeaderFetchUnattended(pending, dedicatedRunning, recoveryRunning, paused bool) bool {
	return pending && !dedicatedRunning && !recoveryRunning && !paused
}

// shouldDeferHeaderRecoveryForBodyIBD is true during deep body IBD when local headers
// already match a fresh network tip. Stale header nTime (sleep/hibernate, 60% frozen
// mesh) must keep recovery dials so getheaders can find a peer that is actually ahead.
// Unknown peer height must NOT suppress recovery: SoftSeed often leaves bodies "behind"
// while NetworkHeaderHeight is still 0, which previously froze getheaders forever.
func shouldDeferHeaderRecoveryForBodyIBD(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || !BodiesBehindHeaders(bs) {
		return false
	}
	if HeaderTipStaleNow(bs.Journal) {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	cont := bs.EffectiveContiguousForIBD(-1)
	if cont < 0 || tip-cont < deepBodyIBDLagHeights {
		return false
	}
	peerH := bs.NetworkHeaderHeight()
	if !plausiblePeerStartHeight(peerH, tip) {
		peerH = 0
	}
	if peerH <= 0 {
		// Unknown network tip: keep header recovery armed (btcd keeps fetching).
		return false
	}
	return int64(peerH) <= tip+headerCatchUpPeerLead
}

// ShouldPauseHeaderCatchUpForBodyIBD is always false. Headers never yield to body
// download: catch the live network header tip first, fill bodies next, then wallet.
// Handshake nStartingHeight matching the local tip used to pause getheaders around
// 60% of mainnet when those peers were also stale.
func ShouldPauseHeaderCatchUpForBodyIBD(bs *BlockStoreCtx, peerStart int32) bool {
	_ = bs
	_ = peerStart
	return false
}

// ShouldRunDedicatedHeaderDespiteBodyPause keeps one headers-only peer alive when local
// header tip still trails the network, even while body peers stay getdata-focused.
// Any peer lead (not only tip+32) warrants a dedicated header link so tip follow stays
// snappy like MemeTracker multi-session sendheaders/getheaders.
func ShouldRunDedicatedHeaderDespiteBodyPause(bs *BlockStoreCtx, peerStart int32) bool {
	if bs == nil || bs.Journal == nil {
		return false
	}
	if outstandingUnknownAnnounced() || HeaderTipStaleNow(bs.Journal) {
		return true
	}
	if peerStart <= 0 {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return true
	}
	return int64(peerStart) > tip
}

// headerBodyIBDPauseMinTip is the header tip height required before deep body IBD may pause getheaders.
// With assumevalid configured, keep headers moving until that height (or resolution) so ConnectBlock can
// skip scripts on buried history - matching Core IBD where AV unlocks after headers include the hash.
func headerBodyIBDPauseMinTip(bs *BlockStoreCtx) int64 {
	const legacyMinTip int64 = 500_000
	if bs == nil || bs.AssumeValid == nil {
		return legacyMinTip
	}
	av := bs.AssumeValid
	hex := strings.TrimSpace(av.HashHex())
	if hex == "" {
		// verify-all / disabled assumevalid: legacy pause once headers are far ahead
		return legacyMinTip
	}
	if h := av.Height(); h >= 0 {
		return h
	}
	if defH := consensus.AssumeValidHeightForHash(hex); defH > 0 {
		return defH
	}
	// Custom unresolved hash: do not pause on the old 500k rule; keep pulling headers until resolved.
	return int64(^uint64(0) >> 1) // MaxInt64
}

// ShouldRunHeaderAdvanceWatchdog is false while body IBD owns the sync pipeline (headers already far ahead).
func ShouldRunHeaderAdvanceWatchdog(j *store.HeaderJournal, bs *BlockStoreCtx, peerStart int32) bool {
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, peerStart) {
		return false
	}
	return shouldContinueHeaderCatchUpDuringIBD(j, peerStart)
}

// blockFetchInvTypes returns getdata inv types for full block download (Dogecoin: no segwit witness round).
func blockFetchInvTypes(p chain.Params) []uint32 {
	_ = p
	return []uint32{wire.InvTypeBlock}
}

// IdleFetchBatchesPerRound is how many progressive getdata rounds assist/relay peers run per idle timeout (primary uses 3).
// Deep body IBD matches MemeBlocks continuous maybeFetch: many refill rounds per wake.
func IdleFetchBatchesPerRound(bs *BlockStoreCtx) int {
	if bs != nil && bs.Journal != nil {
		peerH := bs.NetworkHeaderHeight()
		if peerH <= 0 {
			if pm := livePeerMgr.Load(); pm != nil {
				peerH = robustMaxStartHeight(pm.PeerStartHeights())
			}
		}
		if HeaderTipStaleNow(bs.Journal) || headersBehindPeerTip(bs.Journal, peerH) || outstandingUnknownAnnounced() {
			// Body getdata on the same TCP stream starved inv/sendheaders/getheaders
			// (live: 32 refill rounds, primary sent one getheaders then went silent).
			return 2
		}
	}
	if bs != nil && (BodiesBehindHeaders(bs) || ShouldPauseHeaderCatchUpForBodyIBD(bs, 0)) {
		return 32
	}
	return 2
}

// shouldRefillGetData is ltcd's minInFlightBlocks check: request more before the
// current getdata fully drains so the peer's send buffer stays busy.
func shouldRefillGetData(pending int) bool {
	return pending < minInFlightBlocks
}

// getdataRefillThreshold matches MemeBlocks pipe refill: keep requesting while pending
// is below minInFlightBlocks (32). For smaller near-tip budgets, refill at 3/4 full.
func getdataRefillThreshold(batchCap int) int {
	if batchCap >= ibdGetDataBatch {
		return minInFlightBlocks
	}
	if batchCap > progressiveBatchSize {
		th := (batchCap * 3) / 4
		if th < progressiveBatchSize/2 {
			return progressiveBatchSize / 2
		}
		return th
	}
	if batchCap > 1 {
		th := (batchCap * 3) / 4
		if th < 1 {
			return 1
		}
		return th
	}
	return minInFlightBlocks
}

// shouldRefillGetDataAt mirrors MemeBlocks maybeFetch for fat body-IBD budgets, and
// Core 3/4 refill for near-tip batches.
//
// MemeBlocks:
//
//	room := 256 - inFlight
//	if room <= 0 { stop }
//	if inFlight >= 32 && room < 128 { stop }
//	claim min(room, 128)
//
// Do NOT stop at pending==32 when room still holds a full getdata batch - that
// froze live IBD at ~32 in-flight per peer (26 peers, 1 block in flight).
func shouldRefillGetDataAt(pending, batchCap int) bool {
	if batchCap < 1 {
		batchCap = progressiveBatchSize
	}
	if pending < 0 {
		pending = 0
	}
	if batchCap >= ibdGetDataBatch {
		room := batchCap - pending
		if room <= 0 {
			return false
		}
		if pending < minInFlightBlocks {
			return true
		}
		if room < ibdGetDataBatch {
			return false
		}
		return true
	}
	return pending < getdataRefillThreshold(batchCap)
}

// shouldAggressiveBodyFetch keeps fat getdata (pipeline, skip-disk, full window) while
// stored bodies still lag the header tip - including the near-tip window where
// ConnectBlock is already allowed (gap ≤ BLOCK_DOWNLOAD_WINDOW). Gating these on
// ShouldDeferConnectForBodyDownload alone collapsed near-tip catch-up to ~12 blk/min
// once the gap dropped below 1024 (live: tip≈headers, cont hundreds behind).
func shouldAggressiveBodyFetch(bs *BlockStoreCtx) bool {
	return bs != nil && BodiesBehindHeaders(bs)
}

// ibdBodyFetchWindow is how far ahead of the contiguous hole getdata may run.
// Cap at maxIBDFetchWindow (4096). Prefer workers × initial budget, never inflated lane IDs.
func ibdBodyFetchWindow(bs *BlockStoreCtx, workers int) int64 {
	if workers < 1 {
		workers = maxBlockAssistWorkers
	}
	if workers > maxBlockAssistWorkers+1 {
		workers = maxBlockAssistWorkers + 1
	}
	batch := EffectiveProgressiveBatchSizeForIBD(bs, workers)
	if batch < 1 {
		batch = ibdPeerInFlightInitial
	}
	win := int64(workers) * int64(batch)
	// Bodies still lag headers: allow the full global window so peers stay busy through
	// the last few thousand heights (not only while ConnectBlock is frozen).
	if shouldAggressiveBodyFetch(bs) {
		win = int64(maxIBDFetchWindow)
	}
	if win < int64(blockDownloadWindow) {
		win = int64(blockDownloadWindow)
	}
	if win > int64(maxIBDFetchWindow) {
		win = int64(maxIBDFetchWindow)
	}
	return win
}

// shouldSkipDiskBodyProbe is true while bodies lag headers: treat heights after
// contiguous coverage as missing unless already in-flight. Per-file Stat/locator
// probes on every claim froze getdata at Core-sized ~16 leftover hashes per peer.
func shouldSkipDiskBodyProbe(bs *BlockStoreCtx) bool {
	return shouldAggressiveBodyFetch(bs)
}

// shouldPipelineGetData enables mid-batch getdata refill while bodies lag headers.
func shouldPipelineGetData(bs *BlockStoreCtx) bool {
	return shouldAggressiveBodyFetch(bs)
}

// EffectiveProgressiveBatchSizeForIBD sizes the default getdata claim during body IBD.
// MemeBlocks uses getdataBatch=128 for the whole download; caught-up keeps Core sizing.
func EffectiveProgressiveBatchSizeForIBD(bs *BlockStoreCtx, syncLanes int) int {
	n := EffectiveProgressiveBatchSize(syncLanes)
	if bs == nil {
		return n
	}
	if shouldAggressiveBodyFetch(bs) || ShouldDeferConnectForBodyDownload(bs) || ShouldPauseHeaderCatchUpForBodyIBD(bs, 0) {
		return ibdGetDataBatch
	}
	cont := bs.ContiguousRawHeight()
	if cont >= 1000 {
		return n
	}
	if n > 8 {
		n = 8
	}
	if cont < 32 && n > 4 {
		n = 4
	}
	return n
}

// EffectiveBlockSyncWorkers returns parallel block-download TCP sessions (block-assist pool).
// configured 0 derives from maxOutbound (Core-style: several outbound links for blocks).
func EffectiveBlockSyncWorkers(maxOutbound, configured int) int {
	return EffectiveBlockSyncWorkersOpt(maxOutbound, configured, false)
}

// EffectiveBlockSyncWorkersOpt is EffectiveBlockSyncWorkers with optional IBD optimize boost
// (more assist peers when auto-sized, like Core prioritizing getdata during IBD).
func EffectiveBlockSyncWorkersOpt(maxOutbound, configured int, ibdOptimize bool) int {
	if configured > 0 {
		if configured > maxBlockAssistWorkers {
			return maxBlockAssistWorkers
		}
		if configured < 1 {
			return minBlockAssistWorkers
		}
		return configured
	}
	out := maxOutbound
	if ibdOptimize && out > 0 && out < ibdOptimizeOutboundFloor {
		out = ibdOptimizeOutboundFloor
	}
	n := minBlockAssistWorkers
	if out > 1 {
		n = out - 1
		if n > maxBlockAssistWorkers {
			n = maxBlockAssistWorkers
		}
		if n < minBlockAssistWorkers {
			n = minBlockAssistWorkers
		}
	}
	if ibdOptimize {
		// Saturate body-download lanes: each assist pulls an adaptive 16-256 getdata.
		// Leave one outbound slot for headers/relay when the budget is small; with a
		// Core-or-larger outbound cap (or the IBD floor), run the full assist pool.
		target := out - 1
		if target < minBlockAssistWorkers+2 {
			target = minBlockAssistWorkers + 2
		}
		if out >= ibdOptimizeOutboundFloor {
			target = maxBlockAssistWorkers
		}
		if target > n {
			n = target
		}
		if n > maxBlockAssistWorkers {
			n = maxBlockAssistWorkers
		}
		// Do not re-clamp to the user's low maxoutbound: assist sockets are dedicated
		// download lanes and are what make IBD fast. PeerMgr relay still honors
		// configured maxoutbound separately.
	}
	return n
}

// headerRewindDeferBodyLagMin is how far the header tip may lead contiguous bodies before automatic
// header truncates are skipped (forward block IBD should not chop a 500k header tip while bodies are at 8k).
const headerRewindDeferBodyLagMin int64 = 4096

// maxTipRewindWithBodies allows near-tip reorgs or bad tip repairs while protecting bulk body IBD.
const maxTipRewindWithBodies int64 = 32

// shouldDeferHeaderTipTruncateDuringBodyIBD skips header journal truncates that would
// delete headers already covered by stored bodies, or that would not help forward
// block download (header tip far ahead of stored bodies).
func shouldDeferHeaderTipTruncateDuringBodyIBD(bs *BlockStoreCtx, tip, rewindTo int64) bool {
	if bs == nil {
		return false
	}
	cont := bs.ContiguousRawHeight()
	// Live tip-follow: a bad peer must not chop headers that already have bodies
	// (6387501 → 6385485 left contiguous at 6387462 and froze getdata), unless
	// it is a small tip rewind (reorg or bad block linkage at tip).
	if cont >= 0 && rewindTo < cont {
		if cont-rewindTo > maxTipRewindWithBodies {
			return true
		}
	}
	if !BodiesBehindHeaders(bs) {
		return false
	}
	if cont < 0 || tip <= cont+headerRewindDeferBodyLagMin {
		return false
	}
	return true
}

// BodiesBehindHeaders reports whether raw block files do not yet cover the local header chain.
func BodiesBehindHeaders(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || bs.Raw == nil {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	if tip < 1 {
		// Genesis-only: one cheap probe is required (soft-seed can claim cont=0 without a body).
		return !store.HasStoredBodyAtHeight(bs.Journal, bs.Raw, 0, bs.chainNet())
	}
	// Cache-only clamp for the IBD hot path (no HasStoredBody / locator load).
	cont := bs.EffectiveContiguousCached(-1)
	if cont < 0 {
		return true
	}
	return cont < tip
}

// ShouldDeferConnectForBodyDownload reports deep body IBD, where getdata must keep
// priority over optional indexes and inline work on the network goroutines.
//
// The legacy name is retained for callers which use it as the body-priority phase
// detector. The dedicated connect worker still advances chainActive in bounded
// batches during this phase, matching Core's download-and-connect pipeline.
func ShouldDeferConnectForBodyDownload(bs *BlockStoreCtx) bool {
	if bs == nil || !BodiesBehindHeaders(bs) {
		return false
	}
	// Defer for the entire body fill - not only when gap > 1024 with connect still racing.
	// Near tip (gap ≤ window) allow connect so phase 2 can start.
	return bs.forwardIBDGap() > blockDownloadWindow
}

// ShouldFreezeSecondaryWorkDuringBodyIBD freezes optional indexes and inline
// download-lane ConnectBlock work. It does not freeze the dedicated UTXO connect
// worker, which uses bounded batches while download remains active.
// Also freezes secondary work while stored bodies are more than a short tip
// window ahead of chainActive, so indexes do not steal the disk from connect.
func ShouldFreezeSecondaryWorkDuringBodyIBD(bs *BlockStoreCtx) bool {
	if ShouldDeferConnectForBodyDownload(bs) {
		return true
	}
	return connectHoldBulkReplay(bs)
}

// ShouldDeferConnectForHeaderCatchUp freezes historical ConnectBlock only while
// the header tip still trails live peers (more than headerCatchUpPeerLead).
// Dedicated tip-follow and a 2-minute-old nTime (normal Dogecoin spacing once
// heights match) must not freeze ConnectBlock: live stayed at chainActive ~51k
// with tip==peer and dedicated still running.
// When stored bodies are millions of blocks ahead of chainActive (deep historical replay),
// a transient peer lead at the live tip does not freeze replaying blocks that are already stored.
func ShouldDeferConnectForHeaderCatchUp(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil {
		return false
	}
	if bs.Utxo != nil && bs.ContiguousRawHeight()-bs.Utxo.TipHeight() > 2048 {
		if tip, err := bs.Journal.TipHeight(); err == nil && tip > 100_000 {
			return false
		}
	}
	peerH := bs.NetworkHeaderHeight()
	tip, err := bs.Journal.TipHeight()
	if err == nil && tip >= 0 && peerH > 0 && int64(peerH) > tip+headerCatchUpPeerLead {
		return true
	}
	// Sleep / no peers yet: bodies already at a stale journal tip. Do not burn
	// CPU from genesis-era UTXO until getheaders can tell if the tip is live.
	if peerH <= 0 && !BodiesBehindHeaders(bs) && HeaderTipStaleNow(bs.Journal) {
		return true
	}
	return false
}

// NeedsGenesisBlock is true when height 0 is missing from rawblocks/ but headers exist.
func NeedsGenesisBlock(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || bs.Raw == nil {
		return false
	}
	return !store.HasStoredBodyAtHeight(bs.Journal, bs.Raw, 0, bs.chainNet())
}

// HasLocalHeaderChain reports whether headers.bin has at least genesis stored.
func HasLocalHeaderChain(j *store.HeaderJournal) bool {
	if j == nil {
		return false
	}
	tip, err := j.TipHeight()
	return err == nil && tip >= 0
}

// ShouldDeferHeaderSyncWhileBodiesLag is true when Core would prioritize block download over
// pulling more headers (local header chain already matches the peer's advertised height).
func ShouldDeferHeaderSyncWhileBodiesLag(localTip int64, peerStart int32, bodiesBehind bool) bool {
	if !bodiesBehind || localTip < 1 || peerStart <= 0 {
		return false
	}
	return int64(peerStart) <= localTip+headerCatchUpPeerLead
}

// headersSyncMaxRounds never truncates getheaders because bodies lag. A 2-round cap
// when handshake height matched the local tip froze header sync at ~60% of mainnet.
func headersSyncMaxRounds(localTip int64, peerStart int32, bodiesBehind bool) int {
	_, _, _ = localTip, peerStart, bodiesBehind
	return 4096
}

// ConnectNextHeight is the next block height the UTXO set expects (chainActive+1).
func ConnectNextHeight(bs *BlockStoreCtx) int64 {
	if bs == nil || bs.Utxo == nil {
		return -1
	}
	return bs.Utxo.TipHeight() + 1
}

// ConnectFrontierHeight is the height ConnectTip should work on now. When a UTXO snapshot is
// ahead of stored bodies, this is contiguous+1 (body replay) instead of utxo.Tip+1.
func ConnectFrontierHeight(bs *BlockStoreCtx) int64 {
	if bs == nil || bs.Utxo == nil {
		return -1
	}
	next := bs.Utxo.TipHeight() + 1
	if bs.Journal != nil && bs.Raw != nil {
		if cont := bs.ContiguousRawHeight(); cont >= 0 && bs.Utxo.TipHeight() > cont {
			next = cont + 1
		}
	}
	return next
}

// ConnectBodyGapHeight returns the first height chainActive cannot connect past because the raw
// body is missing, or -1 when connect is not blocked on a missing body.
func ConnectBodyGapHeight(bs *BlockStoreCtx) int64 {
	if bs == nil || bs.Journal == nil || bs.Raw == nil {
		return -1
	}
	next := ConnectFrontierHeight(bs)
	if next < 0 {
		return -1
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || next > tip {
		return -1
	}
	if store.HasStoredBodyAtHeight(bs.Journal, bs.Raw, next, bs.chainNet()) {
		return -1
	}
	return next
}

// PreferConnectFrontierMissing prioritizes the next body needed for ConnectTip over forward orphan gaps.
func PreferConnectFrontierMissing(j *store.HeaderJournal, rs *store.RawBlockStore, low, connectNext int64, net chain.Network) int64 {
	if connectNext < 0 || j == nil || rs == nil {
		return low
	}
	if store.HasStoredBodyAtHeight(j, rs, connectNext, net) {
		return low
	}
	if low < 0 {
		return connectNext
	}
	if connectNext < low {
		// Download-first IBD: UTXO at 0 with bodies at 50k+ must not collapse the
		// getdata window back to height 1 (claims then sit inside already-stored
		// coverage and fetch nothing).
		if low-connectNext > int64(blockDownloadWindow) {
			return low
		}
		return connectNext
	}
	return low
}

// LowestMissingForIBD returns the height forward block download should target next.
func LowestMissingForIBD(j *store.HeaderJournal, rs *store.RawBlockStore, contiguous, tip int64, bs *BlockStoreCtx) (int64, error) {
	if j == nil || rs == nil {
		return -1, nil
	}
	tip = capBodyDownloadTip(bs, tip)
	net := chain.MainnetDogecoin
	if bs != nil {
		net = bs.chainNet()
	}
	if shouldSkipDiskBodyProbe(bs) && contiguous >= 0 {
		low := contiguous + 1
		if low > tip {
			return -1, nil
		}
		// Download-first: getdata hole is ALWAYS contiguous+1. PreferConnectFrontierMissing
		// collapsed lowMissing into the UTXO connect frontier (inside already-covered bodies)
		// and planClaimRange then skipped the real hole via LikelyHasBody forever.
		return low, nil
	}
	low, err := store.LowestMissingAfterContiguous(j, rs, contiguous, tip, net)
	if err != nil {
		return low, err
	}
	if low < 0 && bs != nil && contiguous >= 0 && contiguous < tip {
		bs.extendContiguousIfNextStored()
		contiguous = bs.ContiguousRawHeight()
		low, err = store.LowestMissingAfterContiguous(j, rs, contiguous, tip, net)
		if err != nil {
			return low, err
		}
	}
	if low < 0 && contiguous < tip {
		if contiguous < 0 {
			low = 0
		} else {
			low = contiguous + 1
		}
	}
	connectNext := int64(-1)
	if bs != nil {
		connectNext = ConnectFrontierHeight(bs)
	}
	return PreferConnectFrontierMissing(j, rs, low, connectNext, net), nil
}

// ShouldDeferTipBackfill skips startup tip-aligned getdata when a large historical gap remains
// (Core IBD fills forward from the last common block; tip-first batches create orphan stores).
func ShouldDeferTipBackfill(headerTip, contiguousRaw int64) bool {
	if headerTip < 1 {
		return false
	}
	if contiguousRaw < 0 {
		contiguousRaw = 0
	}
	gap := headerTip - contiguousRaw
	return gap > tipBackfillDeferGap
}

// shouldFillContiguousFrontierFirst reports whether all download lanes should focus on the same
// height window starting at lowMissing (Core forward IBD) instead of striping across a wide range.
func shouldFillContiguousFrontierFirst(bs *BlockStoreCtx, lowMissing int64) bool {
	if bs == nil || bs.Journal == nil || lowMissing < 0 {
		return false
	}
	if gap := ConnectBodyGapHeight(bs); gap >= 0 {
		return true
	}
	if lowMissing == 0 {
		return true // genesis and early heights: all lanes fill from 0, not stripes at 1024+
	}
	cont := bs.ContiguousRawHeight()
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	if lowMissing > cont+1 {
		return true
	}
	if tip < 1 {
		return lowMissing > 0
	}
	return ShouldDeferTipBackfill(tip, cont)
}

// ShouldSuppressInvTxFetchDuringIBD skips inv/tx getdata until chainActive is current.
// Core does not fill the mempool during IBD. Stored block files catching the header
// tip is not enough: txs are checked against the UTXO set, which is chainActive.
// In steady-state tip follow (chainActive within MempoolTipSlackBlocks, bodies within
// 16, or a latched tip that remains inside that slack), mempool inventory is not suppressed.
func ShouldSuppressInvTxFetchDuringIBD(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || bs.Raw == nil {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 1 {
		return false
	}
	cont := bs.EffectiveContiguousForIBD(-1)
	if cont < 0 {
		return true
	}
	activeLag, haveActive := chainActiveLagBlocks(bs, tip)
	if !haveActive || activeLag > rpc.MempoolTipSlackBlocks {
		// A latch taken when only the block files caught up would keep advertising
		// a stale pool as the live mempool for the rest of the process.
		if haveActive && activeLag > rpc.MempoolTipSlackBlocks {
			rpc.ResetIBDExitLatch()
		}
		return true
	}
	bodyLag := tip - cont
	if bodyLag <= 16 {
		rpc.SetIBDExitLatched(true)
		return false
	}
	if rpc.IsIBDExitLatched() && bodyLag <= rpc.MempoolTipSlackBlocks {
		return false
	}
	// Core IsInitialBlockDownload: a chainActive tip younger than -maxtipage (24h) is
	// out of IBD, so the pool fills while a few hundred late bodies are still arriving.
	if chainActiveTipWithinMaxTipAge(bs) {
		return false
	}
	return true
}

// chainActiveTipWithinMaxTipAge reports whether the connected tip's block time is
// within chain.DefaultMaxTipAge of network time (Core -maxtipage freshness test).
func chainActiveTipWithinMaxTipAge(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil || bs.Utxo == nil {
		return false
	}
	h := bs.Utxo.TipHeight()
	if h < 0 {
		return false
	}
	hdr, err := bs.Journal.ReadHeaderAt(h)
	if err != nil || len(hdr) < 80 {
		return false
	}
	blockTime := int64(binary.LittleEndian.Uint32(hdr[68:72]))
	now := bs.NetworkTimeUnix()
	return now-blockTime < chain.DefaultMaxTipAge
}

// chainActiveLagBlocks is header tip minus the UTXO tip. ok is false until a cache exists.
func chainActiveLagBlocks(bs *BlockStoreCtx, tip int64) (lag int64, ok bool) {
	if bs == nil || bs.Utxo == nil {
		return 0, false
	}
	h := bs.Utxo.TipHeight()
	if h < 0 {
		if tip < 0 {
			return 0, true
		}
		return tip + 1, true
	}
	if tip <= h {
		return 0, true
	}
	return tip - h, true
}

// ShouldDropUnsolicitedTxDuringIBD ignores inbound P2P "tx" while chainActive lags the header tip
// (same window as inv/tx getdata quiet). Logs at most every 2 minutes across all peers.
func ShouldDropUnsolicitedTxDuringIBD(bs *BlockStoreCtx) bool {
	if !ShouldSuppressInvTxFetchDuringIBD(bs) {
		return false
	}
	now := time.Now().UnixNano()
	last := lastUnsolicitedTxIBDQuietUnixNano.Load()
	if now-last >= int64(2*time.Minute) && lastUnsolicitedTxIBDQuietUnixNano.CompareAndSwap(last, now) {
		applog.Line("mempool", "chainActive behind the header tip: suppressing unsolicited tx until the spendable chain catches up (Core-style priority)")
	}
	return true
}

// ShouldDeferInvBlockFetch skips inv-driven block getdata far ahead of the contiguous raw
// frontier during forward IBD (Core prioritizes sequential fill from the lowest missing height).
func ShouldDeferInvBlockFetch(bs *BlockStoreCtx, hashLE [32]byte) bool {
	if bs == nil || bs.Journal == nil || bs.Raw == nil {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 1 {
		return false
	}
	h, err := bs.Journal.HeightByBlockHashLE(hashLE)
	if err != nil || h < 0 {
		// No header on disk: getheaders first. After a header rewind, bodies can sit
		// above the journal tip so LowestMissingForIBD reports "nothing missing" and
		// the old path stole the socket for live-tip getdata, discarding headers replies.
		return true
	}
	low, err := LowestMissingForIBD(bs.Journal, bs.Raw, bs.ContiguousRawHeight(), tip, bs)
	if err != nil || low < 0 {
		return false
	}
	if !shouldFillContiguousFrontierFirst(bs, low) {
		return false
	}
	if gap := ConnectBodyGapHeight(bs); gap >= 0 && h > gap+invBlockFetchFrontierSlack {
		return true
	}
	cont := bs.ContiguousRawHeight()
	if cont >= 0 && h > cont+invBlockFetchFrontierSlack {
		return true
	}
	maxFetch := cont + int64(blockDownloadWindow)
	if maxFetch < low+int64(blockDownloadWindow)-1 {
		maxFetch = low + int64(blockDownloadWindow) - 1
	}
	return h > maxFetch
}

// capBodyDownloadTip limits forward getdata to the UTXO snapshot tip while bodies lag during
// snapshot replay (better-than-Core: finish replay before chasing the full header chain).
func capBodyDownloadTip(bs *BlockStoreCtx, headerTip int64) int64 {
	if bs == nil || headerTip < 0 || !bs.utxoAheadOfStoredBodies() {
		return headerTip
	}
	if bs.Utxo == nil {
		return headerTip
	}
	utxoTip := bs.Utxo.TipHeight()
	if utxoTip < 0 || utxoTip >= headerTip {
		return headerTip
	}
	return utxoTip
}

// invBlockFetchWorthwhile reports whether an inv message has any block hash worth fetching now.
func invBlockFetchWorthwhile(bs *BlockStoreCtx, entries []wire.InvEntry) bool {
	for _, e := range entries {
		switch e.Type {
		case wire.InvTypeBlock, wire.InvTypeWitnessBlock:
			height := int64(-1)
			if bs.Journal != nil {
				if h, err := bs.Journal.HeightByBlockHashLE(e.Hash); err == nil {
					height = h
				}
			}
			if bs.rawBodyPresent(e.Hash, height) {
				continue
			}
			if !ShouldDeferInvBlockFetch(bs, e.Hash) {
				return true
			}
		}
	}
	return false
}

// forwardIBDStripeTip caps parallel download stripes during forward IBD when headers are far
// ahead of contiguous bodies. Without this, lane 1+ would fetch height ~tip/3 while height 2 is missing.
func forwardIBDStripeTip(bs *BlockStoreCtx, lowMissing, tip int64) int64 {
	return forwardIBDStripeTipFor(bs, lowMissing, tip, 0)
}

func forwardIBDStripeTipFor(bs *BlockStoreCtx, lowMissing, tip int64, workers int) int64 {
	if bs == nil || tip < 0 || lowMissing < 0 {
		return tip
	}
	if !ShouldDeferTipBackfill(tip, bs.ContiguousRawHeight()) {
		return tip
	}
	win := int64(forwardIBDParallelWindow)
	if shouldFillContiguousFrontierFirst(bs, lowMissing) {
		// Core FindNextBlocksToDownload: every peer walks the same 1024-block window
		// from the hole. Stall-cancel still frees the contiguous height.
		win = ibdBodyFetchWindow(bs, workers)
	}
	hi := lowMissing + win - 1
	if hi > tip {
		hi = tip
	}
	return hi
}

// chunkLaneForWorker maps a sync/relay lane ID onto the parallel chunk worker space
// [0, workers). Lane 0 stays 0 (frontier preference). Relay IDs (>=workers) map onto
// ahead-only lanes 1..workers-1 so they keep pulling fat getdata toward tip.
func chunkLaneForWorker(workerID, workers int) int {
	if workers < 1 {
		return 0
	}
	if workerID < 0 {
		return 0
	}
	if workerID < workers {
		return workerID
	}
	if workers == 1 {
		return 0
	}
	return 1 + (workerID % (workers - 1))
}

// lane0AliveLocked reports whether the primary body lane currently has a peer address.
func (s *progressiveRawState) lane0AliveLocked() bool {
	if s == nil || s.laneAddr == nil {
		return false
	}
	return s.laneAddr[0] != ""
}

// holeFillBatchSize is how many heights the hole-owning lane may claim from contiguous+1.
// Soft-open holes and deep body IBD use a fatter batch so the contiguous tip advances
// at Core-or-better speed (peer budgets already go to 64-256; a hard 16-wide hole starved IBD).
func (s *progressiveRawState) holeFillBatchSize(lowMissing int64, batchCap int) int {
	softOpen := false
	if s != nil {
		s.mu.Lock()
		softOpen = s.softStallFrontier >= 0 && s.softStallFrontier == lowMissing
		s.mu.Unlock()
	}
	return holeFillBatchSizeValue(softOpen, batchCap)
}

// holeFillBatchSizeLocked is holeFillBatchSize when caller already holds s.mu.
func (s *progressiveRawState) holeFillBatchSizeLocked(lowMissing int64, batchCap int) int {
	softOpen := false
	if s != nil {
		softOpen = s.softStallFrontier >= 0 && s.softStallFrontier == lowMissing
	}
	return holeFillBatchSizeValue(softOpen, batchCap)
}

func holeFillBatchSizeValue(softOpen bool, batchCap int) int {
	if batchCap < 1 {
		batchCap = progressiveBatchSize
	}
	// MemeBlocks hole band is holeRace (16); soft-open / deep IBD use a full getdata batch.
	target := holeRace
	if softOpen || batchCap >= ibdGetDataBatch {
		target = ibdGetDataBatch
	} else if batchCap > progressiveBatchSize {
		target = batchCap
		if target > ibdGetDataBatch {
			target = ibdGetDataBatch
		}
	}
	if target > batchCap {
		target = batchCap
	}
	if target < 1 {
		target = 1
	}
	return target
}

// mayClaimContiguousHole reports whether this lane may ask for contiguous+1.
//
// Free hole (!inFlight): any lane may claim. Lane-0 "alive+active" used to block assists
// from a free hole while lane 0 was busy on ahead stripes - live mainnet froze contiguous
// tip with 100+ ahead claims and zero hole in-flight.
//
// Busy hole: up to maxFrontierClaimPeers lanes may race the same height (boost raises the
// cap). Soft-stall peer must not re-claim (HOL death spiral).
func (s *progressiveRawState) mayClaimContiguousHole(bs *BlockStoreCtx, workerID, workers int, lowMissing int64, holeBusy bool) bool {
	if lowMissing < 0 {
		return false
	}
	_ = workers
	s.mu.Lock()
	staller := s.softStallPeer
	// Soft denial expires immediately under MemeBlocks model: do not block productive
	// peers from tip+1 after a soft release (deny TTL previously froze reclaim).
	const softStallDenyTTL = 0 * time.Second
	if staller != "" && !s.softStallAt.IsZero() && (softStallDenyTTL == 0 || time.Since(s.softStallAt) >= softStallDenyTTL) {
		s.softStallPeer = ""
		s.softStallAt = time.Time{}
		staller = ""
	}
	// Hard-stall peer is budget-floored briefly; do not permanently ban it from the hole.
	if staller == "" && s.lastStallPeer != "" && !s.lastStallAt.IsZero() {
		if time.Since(s.lastStallAt) < 2*ibdPeerDeliveryWindow {
			staller = s.lastStallPeer
		}
	}
	self := ""
	if s.laneAddr != nil {
		self = s.laneAddr[workerID]
	}
	already := s.laneClaimsFrontierLocked(lowMissing, workerID)
	dupN := s.frontierClaimCountLocked(lowMissing)
	maxPeers := s.maxFrontierClaimPeersLocked(bs)
	s.mu.Unlock()
	if already {
		return false
	}
	if staller != "" && self != "" && self == staller {
		return false
	}
	if !holeBusy {
		return true
	}
	return dupN < maxPeers
}

func (s *progressiveRawState) frontierClaimCountLocked(h int64) int {
	if s == nil || h < 0 {
		return 0
	}
	s.ensureBodyLeasesLocked()
	lease := s.bodyLeases[h]
	if lease == nil {
		return 0
	}
	return 1 + len(lease.raceLanes)
}

func (s *progressiveRawState) laneClaimsFrontierLocked(h int64, lane int) bool {
	if s == nil || h < 0 || lane < 0 {
		return false
	}
	s.ensureBodyLeasesLocked()
	lease := s.bodyLeases[h]
	if lease == nil {
		return false
	}
	if lease.ownerLane == lane {
		return true
	}
	_, has := lease.raceLanes[lane]
	return has
}

func (s *progressiveRawState) noteFrontierClaimLocked(h int64, lane int) {
	if s == nil || h < 0 || lane < 0 {
		return
	}
	s.ensureBodyLeasesLocked()
	lease := s.bodyLeases[h]
	if lease == nil {
		return
	}
	if lease.ownerLane == lane {
		return
	}
	// Duplicate ownership is allowed only for an overdue frontier lease.
	if time.Since(lease.claimedAt) < holeRaceWait {
		return
	}
	if lease.raceLanes == nil {
		lease.raceLanes = make(map[int]time.Time, maxFrontierClaimPeers)
	}
	lease.raceLanes[lane] = time.Now().Add(holeInFlightTimeout)
}

func (s *progressiveRawState) clearFrontierClaimsLocked(h int64) {
	if s == nil {
		return
	}
	if lease := s.bodyLeases[h]; lease != nil {
		lease.raceLanes = nil
	}
}

// shouldUseParallelBatchChunks reports whether body IBD should assign disjoint ~getdata
// height chunks per lane. Dual-queue IBD: the hole is still preferred first in
// pickParallelChunkClaim / claimBatch, but ahead lanes keep exclusive stripes even while
// shouldFillContiguousFrontierFirst is true so one stalled height cannot freeze all peers.
func shouldUseParallelBatchChunks(bs *BlockStoreCtx, lowMissing int64) bool {
	if bs == nil || lowMissing < 0 {
		return false
	}
	if ConnectBodyGapHeight(bs) >= 0 {
		// Connect gap-fill stays hole-focused (shared window); exclusive stripes hurt here.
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
	gap := tip - cont
	if cont < 0 {
		gap = tip + 1
	}
	// Deep body IBD / large gap: always stripe ahead (hole racing remains shared).
	if gap > int64(blockDownloadWindow)/2 {
		return true
	}
	if shouldFillContiguousFrontierFirst(bs, lowMissing) {
		// Frontier-first with a meaningful gap still needs ahead striping so hole soft-stall
		// does not collapse every lane onto an empty shared window.
		if gap > int64(progressiveBatchSize) {
			return true
		}
		return false
	}
	if cont < 32 {
		return false
	}
	return ShouldDeferConnectForBodyDownload(bs)
}

// syncBatchChunkBounds assigns lane workerID a disjoint getdata chunk of batchSize heights
// within [lowMissing, tip]. slotOffset selects the next round-robin chunk for that lane
// (0 = first chunk for this worker, 1 = workerID+workerCount, …) so a peer that finishes
// ~1000 blocks can immediately claim the next free 1000 without colliding with others.
func syncBatchChunkBounds(lowMissing, tip int64, workerID, workerCount, batchSize, slotOffset int) (lo, hi int64, ok bool) {
	if tip < 0 || lowMissing < 0 || lowMissing > tip || workerCount < 1 || batchSize < 1 {
		return 0, 0, false
	}
	if workerID < 0 || workerID >= workerCount {
		return 0, 0, false
	}
	if slotOffset < 0 {
		slotOffset = 0
	}
	slot := workerID + slotOffset*workerCount
	lo = lowMissing + int64(slot)*int64(batchSize)
	if lo > tip {
		return 0, 0, false
	}
	hi = lo + int64(batchSize) - 1
	if hi > tip {
		hi = tip
	}
	return lo, hi, true
}

// syncStripeBounds assigns each parallel downloader a contiguous height sub-range of [lowMissing, tip]
// so batched getdata stays sequential within a stripe (Core-style parallel block fetch).
func syncStripeBounds(lowMissing, tip int64, workerID, workerCount int) (lo, hi int64, ok bool) {
	if tip < 0 || lowMissing < 0 || lowMissing > tip {
		return 0, 0, false
	}
	if workerCount <= 1 {
		return lowMissing, tip, true
	}
	if workerID < 0 || workerID >= workerCount {
		return 0, 0, false
	}
	n := tip - lowMissing + 1
	span := n / int64(workerCount)
	if span < 1 {
		span = 1
	}
	lo = lowMissing + int64(workerID)*span
	hi = lo + span - 1
	if workerID == workerCount-1 {
		hi = tip
	}
	if lo > tip {
		return 0, 0, false
	}
	return lo, hi, true
}

// rangeHasMissingBlock reports whether any height in [lo, hi] lacks a stored raw block.
func rangeHasMissingBlock(j *store.HeaderJournal, raw *store.RawBlockStore, lo, hi int64, net chain.Network) (bool, error) {
	if j == nil || raw == nil || lo > hi {
		return false, nil
	}
	for h := lo; h <= hi; h++ {
		if !store.HasStoredBodyAtHeight(j, raw, h, net) {
			return true, nil
		}
	}
	return false, nil
}
