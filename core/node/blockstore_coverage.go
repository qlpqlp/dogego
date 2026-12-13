// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/consensus"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

const (
	blockReconnectWindow           = 64
	ibdConnectDeferInterval        = 256 // connect frontier at most this often during assume-valid bulk IBD
	ibdConnectDeferIntervalDeepIBD = 64  // tighter during deep body IBD when header getheaders is paused
	utxoSyncIntervalBulkIBD        = 512
	utxoSyncIntervalNormal         = 64
)

var (
	connectFailLogMu     sync.Mutex
	connectFailLogHeight int64 = -1
	connectFailLogAt     time.Time

	connectProgressLogMu sync.Mutex
	connectProgressLogAt time.Time
)

// structuralBlockReject reports a body that cannot become a valid block.
// Chainstate gaps (missing inputs, UTXO order) are left on disk so connect can retry.
func structuralBlockReject(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	if strings.Contains(s, "inputs unavailable") || strings.Contains(s, "missing prevout") ||
		strings.Contains(s, "not sequential") || strings.Contains(s, "not on the header chain") ||
		strings.Contains(s, "not the header chain") || strings.Contains(s, "missing ancestor") {
		return false
	}
	for _, marker := range []string{
		"bad-cb-", "bad-blk-", "bad-txns-", "bad-txnmrklroot", "bad-chain-id",
		"auxpow:", "unexpected auxpow", "missing auxpow", "block consensus:",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// shouldLogConnectFailure throttles the "connect height N: err" line to once per
// minute per height so a stalled replay is diagnosable without flooding the log.
func shouldLogConnectFailure(height int64) bool {
	connectFailLogMu.Lock()
	defer connectFailLogMu.Unlock()
	if height == connectFailLogHeight && time.Since(connectFailLogAt) < time.Minute {
		return false
	}
	connectFailLogHeight = height
	connectFailLogAt = time.Now()
	return true
}

// maybeLogConnectProgress prints chainActive during a long replay. A 2048-block
// batch only logged when it returned, so a slow stretch looked frozen.
func maybeLogConnectProgress(height, stored int64) {
	connectProgressLogMu.Lock()
	defer connectProgressLogMu.Unlock()
	if !connectProgressLogAt.IsZero() && time.Since(connectProgressLogAt) < 15*time.Second {
		return
	}
	connectProgressLogAt = time.Now()
	applog.Line("utxo", fmt.Sprintf("connect height %d (stored through %d)", height, stored))
}

func (c *BlockStoreCtx) noteBlockStoredAt(height int64) {
	c.noteBlockStoredAtInner(height, true)
}

// noteBlockStoredAtDeferred updates contiguous coverage without UTXO/filter/index side effects
// (used during batched P2P fetch so the read loop is not blocked on heavy IBD hooks).
func (c *BlockStoreCtx) noteBlockStoredAtDeferred(height int64) {
	c.noteBlockStoredAtInner(height, false)
}

func (c *BlockStoreCtx) noteBlockStoredAtInner(height int64, notify bool) {
	if c == nil || height < 0 {
		return
	}
	var notifyCont int64 = -1
	c.contiguousMu.Lock()
	replay := c.utxoSnapshotReplayLocked()
	// Never recompute-from-genesis under contiguousMu (loads locators + O(tip) HasStoredBody).
	// Soft-seed / RepairContiguousCheckpointTip / RevalidateContiguousTip own cold recovery.
	prev := c.contiguousTip
	if height < c.contiguousTip {
		// Historical ConnectBlock below an already-complete body frontier.
		// Do not re-walk the tip (live: every height ~50k restatted 6.3M+1).
		c.contiguousMu.Unlock()
		return
	}
	extendNext := height == c.contiguousTip+1
	seedGenesis := c.contiguousTip < 0 && height == 0
	extendHoleFill := height <= c.contiguousTip && !replay
	j, rs, net := c.Journal, c.Raw, c.chainNet()
	c.contiguousMu.Unlock()

	// Disk probes outside contiguousMu so ContiguousRawHeight / RPC are not stalled.
	if extendNext && j != nil && rs != nil && store.HasStoredBodyAtHeight(j, rs, height, net) {
		c.contiguousMu.Lock()
		if height == c.contiguousTip+1 {
			c.contiguousTip = height
		}
		c.contiguousMu.Unlock()
		if !replay {
			c.extendContiguousForward()
		}
	} else if seedGenesis && j != nil && rs != nil && store.HasStoredBodyAtHeight(j, rs, 0, net) {
		c.contiguousMu.Lock()
		if c.contiguousTip < 0 {
			c.contiguousTip = 0
		}
		c.contiguousMu.Unlock()
	} else if extendHoleFill {
		c.extendContiguousForward()
	}
	// height > contiguous+1: parallel getdata may land ahead of the hole.
	// Do not rescan from genesis: coverage moves when the hole fills.
	c.contiguousMu.Lock()
	if notify && c.onContiguousAdvance != nil && c.contiguousTip >= 0 && c.contiguousTip != prev {
		notifyCont = c.contiguousTip
	}
	doReplay := replay
	maxSteps := 0
	if doReplay {
		maxSteps = replayContiguousMaxSteps(c.contiguousTip, c.Utxo)
	}
	c.contiguousMu.Unlock()
	if doReplay {
		c.advanceReplayContiguous(maxSteps)
		c.contiguousMu.Lock()
		if c.onContiguousAdvance != nil && c.contiguousTip >= 0 && c.contiguousTip != prev {
			notifyCont = c.contiguousTip
		}
		c.contiguousMu.Unlock()
	}
	if notifyCont >= 0 && c.onContiguousAdvance != nil {
		c.onContiguousAdvance(notifyCont)
	}
	if notify {
		c.maybeBackfillAuxNearActivation(height)
	}
}

// maybeBackfillAuxNearActivation fills headers_aux.bin from raw blocks around the auxpow fork (mainnet 371337).
// Scan is limited to [activation, activation+256]; never 0..contiguous during body IBD.
func (c *BlockStoreCtx) maybeBackfillAuxNearActivation(height int64) {
	if c == nil || c.Aux == nil || c.Raw == nil || c.Journal == nil {
		return
	}
	activation := consensus.AuxpowActivationHeight(c.Params.Net)
	if activation <= 0 || c.Params.Net != chain.MainnetDogecoin {
		return
	}
	const window = 256
	if height < activation || height > activation+window {
		return
	}
	if height != activation && height != activation+1 && height%32 != 0 {
		return
	}
	through := activation + window
	tip, err := c.Journal.TipHeight()
	if err != nil {
		return
	}
	if through > tip {
		through = tip
	}
	from := activation
	if height > activation {
		from = height - window
		if from < activation {
			from = activation
		}
	}
	n, err := store.BackfillAuxRange(c.Journal, c.Aux, c.Raw, from, through)
	if err != nil {
		applog.Line("headers", "aux backfill near activation: "+err.Error())
		return
	}
	if n > 0 {
		applog.Line("headers", fmt.Sprintf("aux backfill near activation: %d auxpow record(s) filled (through height %d, header tip %d)", n, through, tip))
	}
}

// maybeBackfillAuxAfterHeaderAdvance fills auxpow slots from raw blocks after header tip moves forward.
func (c *BlockStoreCtx) maybeBackfillAuxAfterHeaderAdvance() {
	if c == nil || c.Aux == nil || c.Raw == nil || c.Journal == nil {
		return
	}
	tip, err := c.Journal.TipHeight()
	if err != nil || tip < 0 {
		return
	}
	from, through, skip := store.AuxBackfillRangeForTip(tip, c.ContiguousRawHeight())
	if skip {
		return
	}
	n, err := store.BackfillAuxRange(c.Journal, c.Aux, c.Raw, from, through)
	if err != nil {
		applog.Line("headers", "aux backfill after header catch-up: "+err.Error())
		return
	}
	if n > 0 {
		applog.Line("headers", fmt.Sprintf("aux backfill after header catch-up: %d auxpow record(s) (through %d, tip %d)", n, through, tip))
	}
}

// extendContiguousIfNextStored walks cached coverage forward while contiguous+1 is on disk.
// Used instead of scanning the header tip for the next hole (O(headers) Stats during IBD).
func (c *BlockStoreCtx) extendContiguousIfNextStored() {
	if c == nil {
		return
	}
	c.extendContiguousForward()
}

// extendContiguousForward extends contiguousTip while consecutive headers have raw bodies.
// HasStoredBody / header reads run WITHOUT contiguousMu so ContiguousRawHeight, RPC, and
// P2P startup are not blocked for the length of a locator walk (live: main goroutine sat
// in reconcileHeaderCatchUpPending for minutes after restart while this ran).
func (c *BlockStoreCtx) extendContiguousForward() {
	if c == nil {
		return
	}
	c.contiguousMu.Lock()
	if c.Journal == nil || c.Raw == nil || c.contiguousTip < 0 {
		c.contiguousMu.Unlock()
		return
	}
	if c.utxoAheadOfStoredBodiesAt(c.contiguousTip) {
		maxSteps := replayContiguousMaxSteps(c.contiguousTip, c.Utxo)
		if maxSteps < 4096 {
			maxSteps = 4096
		}
		c.contiguousMu.Unlock()
		c.advanceReplayContiguous(maxSteps)
		return
	}
	c.contiguousMu.Unlock()
	for {
		c.contiguousMu.Lock()
		if c.Journal == nil || c.Raw == nil || c.contiguousTip < 0 {
			c.contiguousMu.Unlock()
			return
		}
		next := c.contiguousTip + 1
		j, rs, net := c.Journal, c.Raw, c.chainNet()
		c.contiguousMu.Unlock()
		if _, err := j.ReadHeaderAt(next); err != nil {
			return
		}
		if !store.HasStoredBodyAtHeight(j, rs, next, net) {
			return
		}
		c.contiguousMu.Lock()
		if c.contiguousTip+1 == next {
			c.contiguousTip = next
		}
		c.contiguousMu.Unlock()
	}
}

// extendContiguousForwardLocked is the locked helper for short, already-locked callers.
// Do not use for unbounded walks; prefer extendContiguousForward.
func (c *BlockStoreCtx) extendContiguousForwardLocked() {
	if c == nil || c.Journal == nil || c.Raw == nil || c.contiguousTip < 0 {
		return
	}
	if c.utxoAheadOfStoredBodiesAt(c.contiguousTip) {
		maxSteps := replayContiguousMaxSteps(c.contiguousTip, c.Utxo)
		if maxSteps < 4096 {
			maxSteps = 4096
		}
		c.advanceReplayContiguousLocked(maxSteps)
		return
	}
	for {
		next := c.contiguousTip + 1
		if _, err := c.Journal.ReadHeaderAt(next); err != nil {
			return
		}
		if !store.HasStoredBodyAtHeight(c.Journal, c.Raw, next, c.chainNet()) {
			return
		}
		c.contiguousTip = next
	}
}

// advanceReplayContiguous is advanceReplayContiguousLocked with the mutex released around
// each disk probe so UI/P2P readers of ContiguousRawHeight are not stalled.
func (c *BlockStoreCtx) advanceReplayContiguous(maxSteps int) {
	if c == nil || maxSteps <= 0 {
		return
	}
	for step := 0; step < maxSteps; step++ {
		c.contiguousMu.Lock()
		if c.Journal == nil || c.Raw == nil || c.contiguousTip < 0 || !c.utxoSnapshotReplayLocked() {
			c.contiguousMu.Unlock()
			return
		}
		next := c.contiguousTip + 1
		if c.Utxo != nil && next > c.Utxo.TipHeight() {
			c.contiguousMu.Unlock()
			return
		}
		j, rs, net := c.Journal, c.Raw, c.chainNet()
		c.contiguousMu.Unlock()
		if _, err := j.ReadHeaderAt(next); err != nil {
			return
		}
		if !store.HasStoredBodyAtHeight(j, rs, next, net) {
			return
		}
		c.contiguousMu.Lock()
		if c.contiguousTip+1 == next {
			c.contiguousTip = next
		}
		c.contiguousMu.Unlock()
	}
}

// advanceReplayContiguousLocked extends cached coverage by one stored body at a time during
// UTXO-snapshot replay (parallel fetch may store bodies ahead of contiguous+1).
// Caller must hold contiguousMu.
func (c *BlockStoreCtx) advanceReplayContiguousLocked(maxSteps int) {
	if c == nil || c.Journal == nil || c.Raw == nil || maxSteps <= 0 || c.contiguousTip < 0 {
		return
	}
	if !c.utxoSnapshotReplayLocked() {
		return
	}
	for step := 0; step < maxSteps; step++ {
		next := c.contiguousTip + 1
		if c.Utxo != nil && next > c.Utxo.TipHeight() {
			return
		}
		if _, err := c.Journal.ReadHeaderAt(next); err != nil {
			return
		}
		if !store.HasStoredBodyAtHeight(c.Journal, c.Raw, next, c.chainNet()) {
			return
		}
		c.contiguousTip = next
	}
}

// TrySeedContiguousFromCheckpoint restores monotonic raw coverage from rawblocks_sync.json during
// UTXO-snapshot replay. A full genesis scan stops at ancient stub gaps below the replay frontier.
func (c *BlockStoreCtx) TrySeedContiguousFromCheckpoint(height int64) bool {
	if c == nil || height < 0 || c.Journal == nil || c.Raw == nil {
		return false
	}
	if !store.HasStoredBodyAtHeight(c.Journal, c.Raw, height, c.chainNet()) {
		applog.Line("block", fmt.Sprintf("checkpoint seed %d skipped: tip body missing on disk", height))
		return false
	}
	if height > 0 && !store.HasStoredBodyAtHeight(c.Journal, c.Raw, height-1, c.chainNet()) {
		applog.Line("block", fmt.Sprintf("checkpoint seed %d skipped: tip-1 body missing on disk", height))
		return false
	}
	c.contiguousMu.Lock()
	seeded := height > c.contiguousTip
	if seeded {
		c.contiguousTip = height
	}
	c.contiguousMu.Unlock()
	return seeded
}

// contiguousCheckpointWalkBack is how far background repair searches below a failed tip.
const contiguousCheckpointWalkBack = 256

// SoftSeedContiguousFromCheckpoint sets cached coverage from rawblocks_sync.json even when the
// tip spot-check fails. Used so startup never blocks P2P on locator load or disk Stats.
// Does not raise TrustedContiguousFloor: SoftSeed is also used after LightVerify, and a probe
// SoftSeed must not mark an unverified tip as the trusted IBD floor.
func (c *BlockStoreCtx) SoftSeedContiguousFromCheckpoint(height int64) {
	if c == nil || height < 0 {
		return
	}
	c.SeedContiguousTip(height)
}

// SetTrustedContiguousFloor records a verified contiguous height and may move it down.
// NoteTrustedContiguousFloor only raises. A hole found under a SoftSeed checkpoint must
// lower the floor or the next resume jumps back over the hole (live: checkpoint 6.26M,
// download hole 3.57M, UI flipping between them).
func (c *BlockStoreCtx) SetTrustedContiguousFloor(height int64) {
	if c == nil || height < -1 {
		return
	}
	c.trustedContiguousFloor.Store(height)
}

// NoteTrustedContiguousFloor records the last persisted / verified contiguous height
// (rawblocks_sync.json or SyncCheckpointToContiguous). SoftSeed that jumps ContiguousRawHeight
// to the header tip without advancing this floor is clamped by EffectiveContiguousForIBD.
func (c *BlockStoreCtx) NoteTrustedContiguousFloor(height int64) {
	if c == nil || height < 0 {
		return
	}
	for {
		old := c.trustedContiguousFloor.Load()
		if height <= old {
			return
		}
		if c.trustedContiguousFloor.CompareAndSwap(old, height) {
			return
		}
	}
}

// TrustedContiguousFloor is the last verified contiguous height (-1 when unset).
func (c *BlockStoreCtx) TrustedContiguousFloor() int64 {
	if c == nil {
		return -1
	}
	return c.trustedContiguousFloor.Load()
}

// EffectiveContiguousForIBD is ContiguousRawHeight unless SoftSeed jumped ahead of the
// trusted/checkpoint floor. SoftSeed claiming the header tip while a mid-chain hole
// remains (live: SoftSeed=tip, hole at tip−20k, remain=0, getdata idle) must clamp
// IBD back to the verified floor so claimBatch targets floor+1 again.
// EffectiveContiguousCached is the RPC/UI poll path: clamp SoftSeed vs trusted floor
// using in-memory tip only. Never calls HasStoredBody (locator load).
func (c *BlockStoreCtx) EffectiveContiguousCached(checkpointFloor int64) int64 {
	if c == nil {
		return -1
	}
	cont := c.ContiguousRawHeight()
	if cont < 0 {
		return cont
	}
	floor := checkpointFloor
	if tf := c.TrustedContiguousFloor(); tf >= 0 && (floor < 0 || tf > floor) {
		floor = tf
	}
	tip := int64(-1)
	if c.Journal != nil {
		if t, err := c.Journal.TipHeight(); err == nil {
			tip = t
		}
	}
	if floor >= 0 && tip >= 0 && cont >= tip && cont > floor {
		// SoftSeed can claim the header tip while a real hole remains. That
		// still reports the verified floor. Once chainActive has moved past
		// that checkpoint, the floor is not the hole: reporting it made a
		// node at the tip look hundreds of blocks behind and the dock said
		// "Downloading blocks" while no getdata was in flight.
		if c.Utxo != nil {
			uh := c.Utxo.TipHeight()
			if uh >= tip || uh > floor {
				if cont > tip {
					return tip
				}
				return cont
			}
		}
		return floor
	}
	if tip >= 0 && cont > tip {
		return tip
	}
	return cont
}

func (c *BlockStoreCtx) EffectiveContiguousForIBD(checkpointFloor int64) int64 {
	if c == nil {
		return -1
	}
	cont := c.ContiguousRawHeight()
	if cont < 0 {
		return cont
	}
	floor := checkpointFloor
	if tf := c.TrustedContiguousFloor(); tf >= 0 && (floor < 0 || tf > floor) {
		floor = tf
	}
	if c.Journal == nil {
		if floor >= 0 && cont > floor {
			c.ClampContiguousToHeight(floor)
			return floor
		}
		return cont
	}
	tip, err := c.Journal.TipHeight()
	if err != nil || tip < 0 {
		if floor >= 0 && cont > floor {
			c.ClampContiguousToHeight(floor)
			return floor
		}
		return cont
	}
	// SoftSeed / checkpoint above the journal (header rewind leftover).
	if tip >= 0 && cont > tip && c.Raw != nil {
		if store.HasStoredBodyAtHeight(c.Journal, c.Raw, tip, c.chainNet()) {
			if cont != tip {
				applog.Line("block", fmt.Sprintf("clamped SoftSeed contiguous %d → %d (above header tip; tip body present)", cont, tip))
				c.ClampContiguousToHeight(tip)
			}
			cont = tip
		} else {
			clampTo := tip - 1
			if floor >= 0 && floor < tip {
				clampTo = floor
			}
			if clampTo < -1 {
				clampTo = -1
			}
			if cont != clampTo {
				applog.Line("block", fmt.Sprintf("clamped SoftSeed contiguous %d → %d (missing body at header tip %d)", cont, clampTo, tip))
				c.ClampContiguousToHeight(clampTo)
			}
			return clampTo
		}
	}
	// SoftSeed at tip without tip body.
	if cont >= tip && tip >= 0 && c.Raw != nil &&
		!store.HasStoredBodyAtHeight(c.Journal, c.Raw, tip, c.chainNet()) {
		clampTo := tip - 1
		if floor >= 0 && floor < tip {
			clampTo = floor
		}
		if clampTo < -1 {
			clampTo = -1
		}
		if cont != clampTo {
			applog.Line("block", fmt.Sprintf("clamped SoftSeed contiguous %d → %d (missing body at header tip %d)", cont, clampTo, tip))
			c.ClampContiguousToHeight(clampTo)
		}
		return clampTo
	}
	// SoftSeed tip jump only: cached coverage equals (or exceeds) the header tip while
	// the verified floor still trails. SoftSeed sets ContiguousRawHeight=tip; mid-chain
	// holes then look "caught up" unless we clamp IBD back to the floor.
	// Do NOT clamp modest advances above floor - that rewound live IBD progress every
	// poll (cont 3343450 → 3343348) and froze the contiguous frontier.
	// If the tip and the block under it are both stored, coverage really reached the
	// header tip. Rewinding to a stale floor (live: 6395526 → 3346875 every few
	// minutes) is what made the download height jump backward.
	if floor >= 0 && cont > floor && tip >= 0 && cont >= tip {
		if tipBodyAndParentStored(c, tip) {
			c.NoteTrustedContiguousFloor(tip)
			return cont
		}
		if cont != floor {
			applog.Line("block", fmt.Sprintf("clamped SoftSeed contiguous %d → %d (SoftSeed at header tip above trusted floor %d)", cont, floor, floor))
			c.ClampContiguousToHeight(floor)
		}
		return floor
	}
	return cont
}

// tipBodyAndParentStored reports a real tip, not a SoftSeed that only planted the
// tip file. Both the tip and tip-1 must be stored.
func tipBodyAndParentStored(c *BlockStoreCtx, tip int64) bool {
	if c == nil || c.Journal == nil || c.Raw == nil || tip <= 0 {
		return false
	}
	net := c.chainNet()
	if !store.HasStoredBodyAtHeight(c.Journal, c.Raw, tip, net) {
		return false
	}
	return store.HasStoredBodyAtHeight(c.Journal, c.Raw, tip-1, net)
}

// RecoverContiguousFromCheckpoint soft-seeds from rawblocks_sync.json immediately so P2P can
// start. Tip spot-check / walk-back runs via RepairContiguousCheckpointTip in the background
// (first HasStoredBody loads locators.jnl into RAM and must not block dial).
// Does not raise TrustedContiguousFloor: SoftSeed is unverified until Repair/LightVerify.
func (c *BlockStoreCtx) RecoverContiguousFromCheckpoint(seed int64) (got int64, repaired bool) {
	if c == nil || seed < 0 {
		return -1, false
	}
	c.SoftSeedContiguousFromCheckpoint(seed)
	return seed, false
}

// RepairContiguousCheckpointTip spot-checks the checkpoint tip (may load locators.jnl), walks
// back at most contiguousCheckpointWalkBack heights, and purges torn tip bodies. Background only.
func (c *BlockStoreCtx) RepairContiguousCheckpointTip(seed int64) (got int64, repaired bool) {
	if c == nil || seed < 0 {
		return -1, false
	}
	if c.Journal != nil {
		if tip, err := c.Journal.TipHeight(); err == nil && tip >= 0 && seed > tip {
			// Headers rewound below stored bodies: keep the body checkpoint, do not
			// clamp it to the journal tip (that erased 6.38M → 371336 on disk).
			applog.Line("block", fmt.Sprintf("raw checkpoint %d is above header tip %d; keeping body coverage (headers rebuild from bodies)", seed, tip))
			c.SoftSeedContiguousFromCheckpoint(seed)
			return seed, false
		}
	}
	if c.TrySeedContiguousFromCheckpoint(seed) {
		c.NoteTrustedContiguousFloor(seed)
		return seed, false
	}
	net := c.chainNet()
	floor := seed - contiguousCheckpointWalkBack
	if floor < 0 {
		floor = 0
	}
	applog.Line("block", fmt.Sprintf("checkpoint tip %d failed spot-check; walking back up to %d heights and auto-repairing torn bodies", seed, contiguousCheckpointWalkBack))
	for h := seed; h >= floor; h-- {
		if store.ContiguousTipSpotOK(c.Journal, c.Raw, net, h) {
			c.SeedContiguousTip(h)
			c.NoteTrustedContiguousFloor(h)
			if h < seed {
				for x := h + 1; x <= seed; x++ {
					if _, err := c.purgeUnreadableBodyAtHeight(x); err != nil {
						applog.Line("block", fmt.Sprintf("checkpoint repair purge height %d: %v", x, err))
					}
				}
				applog.Line("block", fmt.Sprintf("checkpoint auto-repair: contiguous %d → %d (purged torn tip; P2P continues)", seed, h))
				return h, true
			}
			return h, false
		}
		if _, err := c.purgeUnreadableBodyAtHeight(h); err != nil {
			if h == seed || h == floor || (seed-h)%64 == 0 {
				applog.Line("block", fmt.Sprintf("checkpoint repair purge height %d: %v", h, err))
			}
		}
	}
	c.SoftSeedContiguousFromCheckpoint(floor)
	applog.Line("block", fmt.Sprintf("checkpoint soft-seeded at %d after walk-back (background verify will correct)", floor))
	return floor, true
}

func (c *BlockStoreCtx) seedReplayContiguousIfUnsetLocked() {
	if c == nil || c.contiguousTip >= 0 || c.Journal == nil || c.Raw == nil {
		return
	}
	if !c.utxoSnapshotReplayLocked() {
		return
	}
	if store.HasStoredBodyAtHeight(c.Journal, c.Raw, 0, c.chainNet()) {
		c.contiguousTip = 0
	}
}

// RampReplayContiguousFromDisk advances cached contiguous from disk through the UTXO snapshot
// tip in bounded batches (startup / stall recovery when bodies already exist on disk).
func (c *BlockStoreCtx) RampReplayContiguousFromDisk() int64 {
	if c == nil {
		return -1
	}
	if !c.utxoAheadOfStoredBodies() {
		return c.ContiguousRawHeight()
	}
	start := c.ContiguousRawHeight()
	for {
		before := c.ContiguousRawHeight()
		after := c.AdvanceReplayContiguousFromDisk(replayContiguousMaxStepsFor(c))
		if after <= before {
			break
		}
	}
	cont := c.ContiguousRawHeight()
	if start >= 0 && cont > start {
		applog.Line("block", fmt.Sprintf("replay ramp: contiguous %d â†’ %d (disk advance)", start, cont))
	} else if start < 0 && cont >= 0 {
		applog.Line("block", fmt.Sprintf("replay ramp: contiguous â†’ %d (disk advance)", cont))
	}
	return cont
}

// AdvanceReplayContiguousFromDisk moves cached contiguous forward while height contiguous+1
// has an adequate stored body (UTXO-snapshot body replay only).
func (c *BlockStoreCtx) AdvanceReplayContiguousFromDisk(maxSteps int) int64 {
	if c == nil || maxSteps <= 0 {
		return c.ContiguousRawHeight()
	}
	c.contiguousMu.Lock()
	prev := c.contiguousTip
	if c.contiguousTip < 0 {
		if c.utxoSnapshotReplayLocked() {
			c.seedReplayContiguousIfUnsetLocked()
		} else {
			c.recomputeContiguousTipLocked()
		}
	}
	c.advanceReplayContiguousLocked(maxSteps)
	cont := c.contiguousTip
	fn := c.onContiguousAdvance
	c.contiguousMu.Unlock()
	if fn != nil && cont > prev {
		fn(cont)
	}
	return cont
}

// ClampContiguousToHeight lowers cached raw-body coverage when headers rewind below
// stored files. SeedContiguousTip only moves the cache up, so a leftover body tip
// would stay above the journal.
func (c *BlockStoreCtx) ClampContiguousToHeight(height int64) {
	if c == nil {
		return
	}
	if height < 0 {
		height = -1
	}
	c.contiguousMu.Lock()
	prev := c.contiguousTip
	if c.contiguousTip > height {
		c.contiguousTip = height
	}
	cont := c.contiguousTip
	c.contiguousMu.Unlock()
	c.notifyContiguous(prev, cont)
}

// notifyContiguous tells the UI and rawblocks_sync checkpoint when coverage moves,
// including downward. Callers must not hold contiguousMu.
func (c *BlockStoreCtx) notifyContiguous(prev, cont int64) {
	if c == nil || c.onContiguousAdvance == nil || cont < 0 || cont == prev {
		return
	}
	c.onContiguousAdvance(cont)
}

// SeedContiguousTip sets cached raw-body coverage (e.g. after Core blk index reports full chain).
func (c *BlockStoreCtx) SeedContiguousTip(height int64) {
	if c == nil || height < 0 {
		return
	}
	c.contiguousMu.Lock()
	defer c.contiguousMu.Unlock()
	if height > c.contiguousTip {
		c.contiguousTip = height
	}
}

// contiguousRevalidateWindow bounds how many heights a coverage revalidation probes on
// disk. Core keeps BLOCK_HAVE_DATA per in-memory block index entry and never rescans the
// chain; here the cached contiguous tip plus the persisted checkpoint floor play that
// role. A hole deeper than this window is found by ConnectBlock at the connect frontier
// (recoverBodiesOnConnectGap) and by the download cursor, each targeting one height.
//
// Live mainnet: stall recovery used to call a genesis walk (6.4M HashAt + locator probes)
// while holding contiguousMu. The main P2P loop, every assist worker, the RPC server and
// the dashboard all blocked on ContiguousRawHeight for 15+ minutes per recovery.
const contiguousRevalidateWindow = 4096

// RevalidateContiguousTip re-probes disk for the window just below the cached contiguous
// tip and shrinks coverage when a body is missing there (after a purge). Probes run
// without contiguousMu so readers keep flowing; the result is applied as a clamp only.
func (c *BlockStoreCtx) RevalidateContiguousTip() int64 {
	if c == nil {
		return -1
	}
	c.contiguousMu.Lock()
	prev := c.contiguousTip
	j, rs, net := c.Journal, c.Raw, c.chainNet()
	c.contiguousMu.Unlock()
	if j == nil || rs == nil {
		c.contiguousMu.Lock()
		c.contiguousTip = -1
		c.contiguousMu.Unlock()
		return -1
	}
	var verified int64
	if prev < 0 {
		verified = c.seedContiguousBounded(j, rs, net)
	} else {
		verified = verifiedContiguousBelow(j, rs, net, prev, contiguousRevalidateWindow)
	}
	c.contiguousMu.Lock()
	if prev < 0 {
		if c.contiguousTip < 0 {
			c.contiguousTip = verified
		}
	} else if verified < c.contiguousTip {
		c.contiguousTip = verified
	}
	cont := c.contiguousTip
	fn := c.onContiguousAdvance
	c.contiguousMu.Unlock()
	if cont >= 0 {
		// Bodies stored ahead of the (possibly lowered) tip re-extend step by step
		// with the mutex released around each probe.
		c.extendContiguousForward()
		c.contiguousMu.Lock()
		cont = c.contiguousTip
		c.contiguousMu.Unlock()
	}
	if fn != nil && cont >= 0 && cont != prev {
		fn(cont)
	}
	return cont
}

// verifiedContiguousBelow probes heights (tip-window, tip] and returns the highest height
// such that every probed height at or below it has a stored body. With a hole at h the
// result is h-1 for the lowest hole in the window; with none it returns tip (clamped to
// the header journal tip). Runs without contiguousMu.
func verifiedContiguousBelow(j *store.HeaderJournal, rs *store.RawBlockStore, net chain.Network, tip int64, window int64) int64 {
	if j == nil || rs == nil || tip < 0 {
		return -1
	}
	if jt, err := j.TipHeight(); err == nil && jt >= 0 && tip > jt {
		tip = jt
	}
	if window <= 0 {
		window = 1
	}
	lo := tip - window + 1
	if lo < 0 {
		lo = 0
	}
	cont := tip
	for h := tip; h >= lo; h-- {
		if !store.HasStoredBodyAtHeight(j, rs, h, net) {
			cont = h - 1
		}
	}
	return cont
}

// seedContiguousBounded finds a starting contiguous height when the cache is unset: the
// trusted checkpoint floor when its bodies are present, else a bounded forward walk from
// genesis. extendContiguousForward grows it afterwards one probe at a time.
func (c *BlockStoreCtx) seedContiguousBounded(j *store.HeaderJournal, rs *store.RawBlockStore, net chain.Network) int64 {
	if j == nil || rs == nil {
		return -1
	}
	if floor := c.TrustedContiguousFloor(); floor >= 0 {
		if store.HasStoredBodyAtHeight(j, rs, floor, net) &&
			(floor == 0 || store.HasStoredBodyAtHeight(j, rs, floor-1, net)) {
			return floor
		}
	}
	found := int64(-1)
	for h := int64(0); h < contiguousRevalidateWindow; h++ {
		if _, err := j.ReadHeaderAt(h); err != nil {
			break
		}
		if !store.HasStoredBodyAtHeight(j, rs, h, net) {
			break
		}
		found = h
	}
	return found
}

// maybeClampBundledContiguousFromDisk lowers cached contiguous coverage when disk probe shows
// a torn tail below the in-memory tip. Uses journal+HasStoredBody coverage so leftover per-file
// *.bin after a bundled upgrade are not treated as missing (ProbeBundledContiguousTip alone
// only sees blk*.dat and would falsely rewind ~200k to a few thousand).
func (c *BlockStoreCtx) maybeClampBundledContiguousFromDisk() int64 {
	if c == nil || c.Raw == nil {
		return -1
	}
	if c.Raw.StorageOpts().Layout != store.BlockLayoutBundled {
		return c.ContiguousRawHeight()
	}
	// Use the cached tip only - ContiguousRawHeight() would recompute from genesis when unset.
	c.contiguousMu.Lock()
	seed := c.contiguousTip
	c.contiguousMu.Unlock()
	diskTip := store.ReconcileBundledContiguousTipSeeded(c.Journal, c.Raw, c.chainNet(), seed)
	return c.clampContiguousToDiskTip(diskTip)
}

// clampContiguousToDiskTip applies a previously computed disk tip without re-probing blk*.dat.
// Used at startup after ReconcileBundledContiguousTipSeeded so we do not pay for a second full scan.
func (c *BlockStoreCtx) clampContiguousToDiskTip(diskTip int64) int64 {
	if c == nil {
		return -1
	}
	if diskTip < 0 {
		return c.ContiguousRawHeight()
	}
	c.contiguousMu.Lock()
	prev := c.contiguousTip
	if c.contiguousTip > diskTip {
		c.contiguousTip = diskTip
	}
	cont := c.contiguousTip
	c.contiguousMu.Unlock()
	if prev >= 0 && cont >= 0 && cont < prev {
		applog.Line("recovery", fmt.Sprintf("bundled contiguous clamp %d -> %d from disk probe", prev, cont))
	}
	return cont
}

// utxoAheadOfStoredBodies reports a UTXO snapshot loaded past readable raw-body coverage.
func (c *BlockStoreCtx) utxoAheadOfStoredBodies() bool {
	if c == nil || c.Utxo == nil {
		return false
	}
	cont := c.ContiguousRawHeight()
	return c.utxoAheadOfStoredBodiesAt(cont)
}

func (c *BlockStoreCtx) utxoAheadOfStoredBodiesAt(cont int64) bool {
	if c == nil || c.Utxo == nil {
		return false
	}
	if cont < 0 {
		return c.Utxo.TipHeight() >= 0
	}
	return c.Utxo.TipHeight() > cont
}

// utxoSnapshotReplayLocked reports UTXO-snapshot-ahead body replay (caller holds contiguousMu).
func (c *BlockStoreCtx) utxoSnapshotReplayLocked() bool {
	if c == nil || c.Utxo == nil {
		return false
	}
	if c.Utxo.TipHeight() < 0 {
		return false
	}
	if c.contiguousTip < 0 {
		return true
	}
	return c.Utxo.TipHeight() > c.contiguousTip
}

// shrinkContiguousTipAfterBodyRemoved lowers cached coverage when a purge creates a gap at
// or just ahead of the connect frontier. Purges far below contiguous+1 do not move the tip
// (avoids replay regressions when stub batches touch ancient heights).
func (c *BlockStoreCtx) shrinkContiguousTipAfterBodyRemoved(height int64) {
	if c == nil || height < 0 {
		return
	}
	c.contiguousMu.Lock()
	if height > c.contiguousTip+1 {
		c.contiguousMu.Unlock()
		return
	}
	// During snapshot replay, stall recovery may purge corrupt stubs at ancient heights
	// while cached contiguous reflects bodies stored far ahead - do not rewind the cache.
	if c.utxoSnapshotReplayLocked() && height < c.contiguousTip {
		c.contiguousMu.Unlock()
		return
	}
	prev := c.contiguousTip
	if c.contiguousTip >= height {
		c.contiguousTip = height - 1
	}
	cont := c.contiguousTip
	c.contiguousMu.Unlock()
	c.notifyContiguous(prev, cont)
}

// RefreshContiguousTip extends or recomputes cached contiguous coverage from disk.
// Call during IBD when parallel lanes may have stored bodies ahead of the cached tip.
func (c *BlockStoreCtx) RefreshContiguousTip() int64 {
	if c == nil {
		return -1
	}
	c.contiguousMu.Lock()
	prev := c.contiguousTip
	if c.contiguousTip < 0 {
		if c.utxoSnapshotReplayLocked() {
			c.seedReplayContiguousIfUnsetLocked()
		} else {
			c.recomputeContiguousTipLocked()
		}
		cont := c.contiguousTip
		fn := c.onContiguousAdvance
		c.contiguousMu.Unlock()
		if fn != nil && cont > prev {
			fn(cont)
		}
		return cont
	}
	replay := c.utxoSnapshotReplayLocked()
	ahead := c.utxoAheadOfStoredBodiesAt(c.contiguousTip)
	c.contiguousMu.Unlock()
	if replay {
		c.advanceReplayContiguous(replayContiguousMaxSteps(prev, c.Utxo))
	} else if !ahead {
		c.extendContiguousForward()
	}
	c.contiguousMu.Lock()
	cont := c.contiguousTip
	fn := c.onContiguousAdvance
	c.contiguousMu.Unlock()
	if fn != nil && cont > prev {
		fn(cont)
	}
	return cont
}

// ContiguousRawHeight returns the cached highest height with stored raw blocks for every height in [0,h].
// Returns -1 when unknown. Never walks the journal here: a cold tip used to recompute under
// contiguousMu (HasStoredBody per height, often after loading locators.jnl), which blocked
// SoftSeedContiguousFromCheckpoint and froze startup/P2P for hours while the Web UI showed 0 bodies.
// Seed via SoftSeedContiguousFromCheckpoint / TrySeedContiguousFromCheckpoint / noteBlockStoredAt,
// or call RevalidateContiguousTip for an explicit disk rescan.
func (c *BlockStoreCtx) ContiguousRawHeight() int64 {
	if c == nil {
		return -1
	}
	// RLock so getblockcount / getdifficulty / IBD pollers do not serialize
	// behind noteBlockStoredAt writers (was exclusive Lock and stalled RPC).
	c.contiguousMu.RLock()
	defer c.contiguousMu.RUnlock()
	return c.contiguousTip
}

// ResetContiguousTip clears cached raw-body coverage (after a header reorg prune).
func (c *BlockStoreCtx) ResetContiguousTip() {
	if c == nil {
		return
	}
	if ShouldPreserveContiguousCache(c) {
		return
	}
	c.contiguousMu.Lock()
	c.contiguousTip = -1
	c.contiguousMu.Unlock()
}

// recomputeContiguousTipLocked seeds an unset cache with a bounded number of disk probes
// (caller holds contiguousMu). It never walks the whole chain under the mutex; coverage
// beyond the seed grows through extendContiguousForward / noteBlockStoredAt.
func (c *BlockStoreCtx) recomputeContiguousTipLocked() {
	if c == nil || c.Journal == nil || c.Raw == nil {
		if c != nil {
			c.contiguousTip = -1
		}
		return
	}
	// Compute into a local so concurrent ContiguousRawHeight readers never see -1
	// mid-pass (that used to trigger nested genesis scans on every claim).
	c.contiguousTip = c.seedContiguousBounded(c.Journal, c.Raw, c.chainNet())
}

// hasAncestorBlockBodies reports whether raw block files exist for heights [0, height).
func (c *BlockStoreCtx) hasAncestorBlockBodies(height int64) bool {
	if c == nil || c.Journal == nil || c.Raw == nil {
		return false
	}
	if height <= 0 {
		return true
	}
	c.contiguousMu.Lock()
	if c.contiguousTip < 0 {
		c.recomputeContiguousTipLocked()
	}
	// Trust the coverage cache. Restatting height-1 on every ConnectBlock
	// (HashAt + file stat) dominated post-download UTXO replay.
	known := c.contiguousTip
	fast := known >= 0 && known >= height-1
	c.contiguousMu.Unlock()
	if fast {
		return true
	}
	// Heights at or below the cached tip are covered; probe only the span above it.
	for h := height - 1; h > known; h-- {
		if !store.HasStoredBodyAtHeight(c.Journal, c.Raw, h, c.chainNet()) {
			return false
		}
	}
	return true
}

// ConnectBlockAtPayload runs Core ConnectBlock validation on serialized block bytes.
func (c *BlockStoreCtx) ConnectBlockAtPayload(payload []byte, height int64) error {
	return c.tryConnectBlockPayloadRaw(payload, height)
}

func (c *BlockStoreCtx) tryConnectBlockPayloadRaw(raw []byte, height int64) error {
	return c.tryConnectBlockPayloadRawWindow(raw, height, nil)
}

// tryConnectBlockPayloadRawWindow connects one block. window is an optional
// batched UTXO prefetch owned by the connect-frontier loop (local map only).
// Never share a window map across goroutines: NUCBOX crashed with
// "concurrent map read and map write" when store-path connect raced catch-up
// on BlockStoreCtx.connectInputPrefetch.
//
// Connect is serialized (Core holds cs_main for ConnectBlock). Unserialized,
// store-path connect and catch-up validated the same tip block at once: the
// winner spent its inputs, the loser then failed with "inputs unavailable",
// and the repair restored a coin the active chain had already spent.
func (c *BlockStoreCtx) tryConnectBlockPayloadRawWindow(raw []byte, height int64, window map[[36]byte]store.UtxoEntry) error {
	if c == nil || len(raw) < 80 {
		return nil
	}
	if c.TxIndex == nil {
		if height >= 0 {
			if err := consensus.CheckBlockPayload(raw, pow.BlockHashLE(raw[:80]), height, c.chainNet()); err != nil {
				return fmt.Errorf("block consensus: %w", err)
			}
		}
		return nil
	}
	blockConnectMu.Lock()
	defer blockConnectMu.Unlock()
	return c.connectBlockPayloadLocked(raw, height, window)
}

// blockConnectMu serializes ConnectBlock validate+apply across all connect paths.
var blockConnectMu sync.Mutex

func (c *BlockStoreCtx) connectBlockPayloadLocked(raw []byte, height int64, window map[[36]byte]store.UtxoEntry) error {
	// Parallel assist/catch-up workers often race the same height; skip if chainActive is already there.
	// A tip block stored while chainActive is still far behind must not run ConnectBlock:
	// script checks on a block that cannot apply held body download to a few blocks a minute
	// after sleep (headers were current, bodies were a few hundred behind).
	if c.Utxo != nil && height >= 0 {
		tip := c.Utxo.TipHeight()
		if tip >= height {
			// Another worker already advanced chainActive past this height.
			// Still prune the pool: UTXO may have advanced without this path's
			// RemoveForBlockRaw (snapshot race / re-entry), leaving mined txs counted.
			c.pruneMempoolForConnectedBlock(raw)
			return nil
		}
		if tip >= 0 && height != tip+1 {
			return fmt.Errorf("utxo apply: utxo cache: height %d not sequential (tip %d)", height, tip)
		}
	}
	// Core ConnectTip only connects the block the best header chain has at that
	// height. Live: a fork reorg truncated headers to 6448039, a stored body for
	// the losing 6448040 was still connected, and the next truncate could not
	// disconnect it.
	if c.Journal != nil && height >= 0 {
		h80, err := c.Journal.ReadHeaderAt(height)
		if err != nil {
			return fmt.Errorf("connect height %d: not on the header chain: %w", height, err)
		}
		if !bytes.Equal(h80, raw[:80]) {
			return fmt.Errorf("connect height %d: block is not the header chain's block at that height", height)
		}
	}
	if height >= 0 {
		if err := consensus.CheckBlockPayload(raw, pow.BlockHashLE(raw[:80]), height, c.chainNet()); err != nil {
			return fmt.Errorf("block consensus: %w", err)
		}
	}
	if !c.hasAncestorBlockBodies(height) {
		return fmt.Errorf("missing ancestor raw blocks through height %d", height-1)
	}
	var chainView consensus.PrevOutView = &consensus.ChainPrevOutView{Index: c.TxIndex, Raw: c.Raw}
	if c.Utxo != nil && c.Utxo.TipHeight() >= height-1 {
		chainView = consensus.MultiPrevOutView{
			consensus.UtxoPrevOutView{Source: c.Utxo},
			&consensus.ChainPrevOutView{Index: c.TxIndex, Raw: c.Raw},
		}
	}
	hdr, err := wire.BlockHeaderFromPayload(raw)
	if err != nil {
		return err
	}
	txs, err := wire.ParseBlockTxs(raw)
	if err != nil {
		return err
	}
	var prefetched map[[36]byte]store.UtxoEntry
	if c.Utxo != nil && c.Utxo.TipHeight() >= height-1 {
		views := []consensus.PrevOutView{
			consensus.UtxoPrevOutView{Source: c.Utxo},
			&consensus.ChainPrevOutView{Index: c.TxIndex, Raw: c.Raw},
		}
		pre := utxoPrefetchView{}
		if len(window) > 0 {
			pre.m = prefetchHitsForBlock(window, txs)
		}
		if len(pre.m) == 0 {
			pre = prefetchBlockInputs(c.Utxo, txs, height)
		}
		if len(pre.m) > 0 {
			prefetched = pre.m
			views = append([]consensus.PrevOutView{pre}, views...)
		}
		chainView = consensus.MultiPrevOutView(views)
	}
	if err := consensus.ConnectBlockTxs(txs, raw, hdr, height, c.Params.Net, chainView, c.TxIndex, c.Journal); err != nil {
		if c.Utxo != nil && c.Utxo.TipHeight() >= height {
			// This height is already connected, so its own spends are why the
			// inputs look unavailable. That must never reach the coin repair.
			c.pruneMempoolForConnectedBlock(raw)
			return nil
		}
		return err
	}
	// Another worker may have connected this height while we validated.
	if c.Utxo != nil && c.Utxo.TipHeight() >= height {
		c.pruneMempoolForConnectedBlock(raw)
		return nil
	}
	// Index after connect (Core-style). During deep body IBD defer file-per-txid index so
	// getdata stays ahead of disk; UTXO ApplyBlock still advances chainActive. Index resumes
	// once bodies catch headers (ShouldDeferTxIndexOnPut becomes false).
	if c.Raw != nil && !ShouldDeferTxIndexOnPut(c) {
		c.Raw.IndexStoredBlock(pow.BlockHashLE(raw[:80]), raw)
	}
	if c.shouldUpdateFeeHistoryOnConnect() {
		c.FeeHistory.NotifyBlockHeight(height)
		c.FeeHistory.RecordBlockConnectedRaw(raw, chainView)
		// Rewrite the fee files only when this block closes the stored gap.
		// A full rewrite on every height in the last few hundred blocks held
		// connect to about one block a minute.
		if c.shouldPersistFeeHistoryOnConnect() {
			if c.FeeHistoryPath != "" {
				_ = c.FeeHistory.SaveFile(c.FeeHistoryPath)
			}
			if c.FeeEstimatesDatPath != "" {
				_ = c.FeeHistory.SaveCoreFeeEstimatesDat(c.FeeEstimatesDatPath)
			}
		}
	}
	if c.Utxo != nil {
		prevTip := c.Utxo.TipHeight()
		if c.Journal != nil {
			if hdrTip, err := c.Journal.TipHeight(); err == nil {
				c.Utxo.SetBlockUndoFloor(hdrTip - store.BlockUndoKeep)
			}
		}
		if err := c.Utxo.ApplyParsedTxsPrefetched(txs, height, prefetched); err != nil {
			return fmt.Errorf("utxo apply: %w", err)
		}
		if c.Utxo.TipHeight() > prevTip {
			// The window snapshot was taken before this spend. Drop it so the
			// next block cannot treat the same coin as still unspent.
			dropPrefetchedSpends(window, txs)
			h := c.Utxo.TipHeight()
			// Deep catch-up: a per-block wallet DB write (and a third full tx walk)
			// held ConnectBlock to a few blocks per second. History scan owns that
			// range and reads blk*.dat sequentially.
			if c.onWalletBlockConnected != nil && ConnectCatchUpLag(c, c.Utxo) <= 512 {
				if err := c.onWalletBlockConnected(raw, h); err != nil {
					// Wallet indexing is recoverable state, not consensus. Keep the
					// connected chain moving and let the wallet recovery cursor retry.
					applog.Line("wallet", fmt.Sprintf("connect hook height %d: %v", h, err))
				}
			}
			lag := ConnectCatchUpLag(c, c.Utxo)
			if lag <= 64 || h%64 == 0 {
				NoteBlockConnected(h)
			} else {
				RecordIBDConnectAdvance(h)
			}
			SetAdvertisedVersionStartHeight(h)
			if c.onChainActiveAdvance != nil {
				if lag <= 8192 || h%64 == 0 {
					c.onChainActiveAdvance(h)
				}
			}
		}
	}
	c.pruneMempoolForConnectedBlock(raw)
	return nil
}

// mempoolPruneMaxConnectLag is Core's mempool expiry (336h) in Dogecoin blocks.
// A block further behind stored bodies cannot confirm anything still in the
// pool; Put-time sideband prune already ran when the body was stored.
const mempoolPruneMaxConnectLag = 20160

// pruneMempoolForConnectedBlock drops pool txs confirmed or conflicted by raw.
// Deep historical replay skips it: three full tx walks and two TxHash per tx
// on every 2014-era block were 22% of connect time.
func (c *BlockStoreCtx) pruneMempoolForConnectedBlock(raw []byte) {
	if c == nil || c.Mempool == nil {
		return
	}
	if c.Utxo != nil && ConnectCatchUpLag(c, c.Utxo) > mempoolPruneMaxConnectLag {
		return
	}
	c.Mempool.RemoveForBlockRaw(raw)
}

// shouldUpdateFeeHistoryOnConnect skips fee estimator work during deep body IBD and while
// UTXO connect lag is still large (SaveFile every height starved ConnectBlock).
func (c *BlockStoreCtx) shouldUpdateFeeHistoryOnConnect() bool {
	if c == nil || c.FeeHistory == nil {
		return false
	}
	if BodiesBehindHeaders(c) {
		return false
	}
	if c.Utxo != nil && ConnectCatchUpLag(c, c.Utxo) > 512 {
		return false
	}
	return true
}

// shouldPersistFeeHistoryOnConnect writes fee files when connect is on the
// stored tip. While a gap remains, estimates stay in memory and one rewrite
// happens on the block that closes the gap.
func (c *BlockStoreCtx) shouldPersistFeeHistoryOnConnect() bool {
	if c == nil || c.Utxo == nil {
		return true
	}
	return ConnectCatchUpLag(c, c.Utxo) <= 1
}

// effectiveIBDConnectDeferInterval throttles maybeConnectFrontier during bulk assume-valid IBD.
func effectiveIBDConnectDeferInterval(c *BlockStoreCtx) int64 {
	if c != nil && ShouldPauseHeaderCatchUpForBodyIBD(c, 0) {
		return ibdConnectDeferIntervalDeepIBD
	}
	return ibdConnectDeferInterval
}

func (c *BlockStoreCtx) forwardIBDGap() int64 {
	if c == nil || c.Journal == nil {
		return 0
	}
	tip, err := c.Journal.TipHeight()
	if err != nil || tip < 0 {
		return 0
	}
	cont := c.ContiguousRawHeight()
	if cont < 0 {
		return tip + 1
	}
	if tip <= cont {
		return 0
	}
	return tip - cont
}

// deferConnectDuringIBD skips per-block ConnectBlock while downloading deep history (UTXO catch-up replays later).
func (c *BlockStoreCtx) deferConnectDuringIBD(height int64) bool {
	if c == nil || !BodiesBehindHeaders(c) {
		return false
	}
	// Phase 1: freeze ConnectBlock for every height while bodies lag headers.
	if ShouldFreezeSecondaryWorkDuringBodyIBD(c) {
		return true
	}
	// Core always connects genesis-adjacent blocks (coinbase subsidy, maturity, index); do not defer below the forward-IBD window.
	if height < forwardIBDParallelWindow {
		return false
	}
	cont := c.ContiguousRawHeight()
	gap := c.forwardIBDGap()
	// Inv/orphan blocks far ahead of the raw frontier: store only until the gap closes.
	if gap > forwardIBDParallelWindow && height > cont+128 {
		return true
	}
	if c.AssumeValid == nil || !c.AssumeValid.Resolved() {
		return false
	}
	avH := c.AssumeValid.Height()
	if height > avH {
		return false
	}
	tip, _ := c.Journal.TipHeight()
	if tip >= 0 && tip-height < consensus.AssumeValidTipWindow {
		return false
	}
	return true
}

// maybeConnectFrontier runs ConnectTip during IBD only on a throttled schedule in the assume-valid zone.
func (c *BlockStoreCtx) maybeConnectFrontier() {
	if c == nil || c.utxoAheadOfStoredBodies() {
		return
	}
	if ShouldDeferConnectForBodyDownload(c) {
		return
	}
	cont := c.ContiguousRawHeight()
	if c.deferConnectDuringIBD(cont) {
		if cont >= 0 && cont%effectiveIBDConnectDeferInterval(c) != 0 && cont != c.AssumeValid.Height() {
			return
		}
	}
	c.tryConnectContiguousFrontier()
}

// FlushDeferredConnect runs ConnectTip after bulk download (assume-valid zone may have skipped per-batch connect).
// During deep body IBD, use the throttled frontier path so every getdata batch does not kick a full connect storm.
func (c *BlockStoreCtx) FlushDeferredConnect() {
	if c == nil || c.utxoAheadOfStoredBodies() {
		return
	}
	if UtxoSnapshotLoadPending() {
		return
	}
	if ShouldDeferConnectForHeaderCatchUp(c) {
		return
	}
	if ShouldDeferConnectForBodyDownload(c) {
		return
	}
	if ShouldPauseHeaderCatchUpForBodyIBD(c, 0) {
		c.maybeConnectFrontier()
		return
	}
	c.tryConnectContiguousFrontier()
}

// tryConnectContiguousFrontier runs ConnectTip from chainActive+1 through the contiguous raw frontier (Core path).
// Uses TryLock so parallel block-assist workers do not pile up redundant ConnectBlock work.
func (c *BlockStoreCtx) tryConnectContiguousFrontier() {
	if c == nil {
		return
	}
	if UtxoSnapshotLoadPending() {
		return
	}
	if !utxoConnectMu.TryLock() {
		return
	}
	defer utxoConnectMu.Unlock()
	c.tryConnectContiguousFrontierSteps(connectFrontierMaxSteps(c))
}

// tryConnectContiguousFrontierSteps connects at most maxSteps blocks (0 = no-op).
func (c *BlockStoreCtx) tryConnectContiguousFrontierSteps(maxSteps int) {
	if c == nil || c.Journal == nil || c.Raw == nil || c.TxIndex == nil || maxSteps <= 0 {
		return
	}
	if c.utxoAheadOfStoredBodies() {
		return
	}
	var seq *store.ContiguousSeq
	// Parallel IBD stores bodies out of height order, so the append-order reader
	// often yields the wrong height right after being positioned. Stop re-opening it
	// for this batch after a few misses: each open lists blk*.dat and re-seeks, and
	// locator Get already keeps the blk*.dat handle cached.
	seqMisses := 0
	const seqMaxMisses = 3
	// Bodies downloaded in parallel are not stored in height order. Once the
	// append-order reader gives up, load a window sorted by blk file offset.
	ahead := map[int64][]byte{}
	// Local window only: never stash on BlockStoreCtx (store-path connect raced it).
	var windowPrefetch map[[36]byte]store.UtxoEntry
	defer func() {
		if seq != nil {
			seq.Close()
		}
	}()
	journalTip := int64(-2)
	for step := 0; step < maxSteps; step++ {
		if ConnectStopRequested() {
			return
		}
		cont := c.ContiguousRawHeight()
		next := int64(0)
		if c.Utxo != nil {
			next = c.Utxo.TipHeight() + 1
			if cont >= 0 && c.Utxo.TipHeight() > cont {
				next = cont + 1
			}
		}
		if journalTip < -1 || next > journalTip {
			tip, err := c.Journal.TipHeight()
			if err != nil || next > tip {
				return
			}
			journalTip = tip
		}
		if !c.hasAncestorBlockBodies(next) {
			if BodiesBehindHeaders(c) {
				applog.Line("block", fmt.Sprintf("connect height %d: missing ancestor raw bodies", next))
			}
			return
		}
		h80, err := c.Journal.ReadHeaderAt(next)
		if err != nil {
			if BodiesBehindHeaders(c) {
				applog.Line("block", fmt.Sprintf("connect height %d: read header: %v", next, err))
			}
			return
		}
		if c.ContiguousRawHeight() < next && !store.HasStoredBodyAtHeight(c.Journal, c.Raw, next, c.chainNet()) {
			if BodiesBehindHeaders(c) {
				applog.Line("block", fmt.Sprintf("connect height %d: raw body missing or undersized on disk", next))
				c.recoverBodiesOnConnectGap(next)
			}
			return
		}
		id := pow.BlockHashLE(h80)
		var raw []byte
		if seq != nil {
			gotH, hash, body, serr := seq.Next()
			if serr == nil && gotH == next && hash == id {
				raw = body
			} else {
				seq.Close()
				seq = nil
				seqMisses++
			}
		}
		if raw == nil {
			if b, ok := ahead[next]; ok {
				raw = b
				delete(ahead, next)
			}
		}
		if raw == nil && seqMisses >= seqMaxMisses && len(ahead) == 0 {
			ahead = c.preloadBodiesInFileOrder(next, journalTip, 128)
			// One chainstate read for the whole window. Per-block prefetch
			// waited out every miss before the next block could start.
			if len(ahead) > 1 {
				windowPrefetch = prefetchStoredBodies(c.Utxo, ahead)
			}
			if b, ok := ahead[next]; ok {
				raw = b
				delete(ahead, next)
			}
		}
		if raw == nil {
			var err error
			raw, err = c.Raw.Get(id)
			if err != nil {
				// Always throttle: BodiesBehindHeaders is often true by one tip
				// header and used to flood the log (and disk) at ~10 lines/sec,
				// starving RPC under memory pressure on small hosts.
				if shouldLogConnectFailure(next) {
					applog.Line("block", fmt.Sprintf("connect height %d: load raw block: %v", next, err))
				}
				if strings.Contains(err.Error(), "hash mismatch") || strings.Contains(err.Error(), "block not in store") {
					_ = c.Raw.Remove(id)
				}
				c.recoverBodiesOnConnectGap(next)
				return
			}
			if seqMisses < seqMaxMisses {
				if s, oerr := c.Raw.OpenContiguousSeqIfLocated(next, id); oerr == nil {
					seq = s
					gotH, hash, _, serr := seq.Next()
					if serr != nil || gotH != next || hash != id {
						seq.Close()
						seq = nil
						seqMisses++
					}
				} else {
					seqMisses++
				}
			}
		}
		if err := c.tryConnectBlockPayloadRawWindow(raw, next, windowPrefetch); err != nil {
			if structuralBlockReject(err) && c.Raw != nil {
				_ = c.Raw.Remove(id)
				applog.Line("block", fmt.Sprintf("connect height %d: removed body that failed block rules: %v", next, err))
				return
			}
			noteConnectFailForUtxoRepair(next, err)
			if next < 32 || shouldLogConnectFailure(next) {
				applog.Line("block", fmt.Sprintf("connect height %d: %v%s", next, err, consensus.LegacySubsidyBugHint(err)))
			}
			repaired := false
			if connectErrNeedsUtxoReplay(err) {
				// Missing coins are restored from the tx index. Reindexing 512
				// blocks around the tip on every such failure reread the same
				// bodies and did not put those coins back.
				if maybeRepairUtxoOnInputsUnavailable(c, next, err) {
					repaired = true
				}
			}
			if !repaired && connectErrNeedsTxIndexRepair(err) {
				maybeRepairTxIndexOnConnectErr(c, err)
				repaired = true
			}
			if !repaired {
				return
			}
			if err = c.tryConnectBlockPayloadRawWindow(raw, next, windowPrefetch); err != nil {
				noteConnectFailForUtxoRepair(next, err)
				return
			}
		} else {
			clearUtxoInputsUnavailableStreak()
		}
		if len(ahead) == 0 {
			windowPrefetch = nil
		}
		if c.Utxo != nil && c.Utxo.TipHeight() == next && ConnectCatchUpLag(c, c.Utxo) > 1024 {
			maybeLogConnectProgress(next, c.ContiguousRawHeight())
		}
		if c.ContiguousRawHeight() <= next {
			c.noteBlockStoredAt(next)
		}
		if ShouldAnnounceConnectedBlocks(c) {
			AnnounceBlockHash(c.announce, id, raw, "")
		}
	}
}

// preloadBodiesInFileOrder reads a height window in blk-file order.
func (c *BlockStoreCtx) preloadBodiesInFileOrder(start, journalTip int64, n int) map[int64][]byte {
	if c == nil || c.Journal == nil || c.Raw == nil || n <= 0 {
		return nil
	}
	if n > 128 {
		n = 128
	}
	heights := make([]int64, 0, n)
	hashes := make([][32]byte, 0, n)
	for h := start; h < start+int64(n); h++ {
		if journalTip >= 0 && h > journalTip {
			break
		}
		h80, err := c.Journal.ReadHeaderAt(h)
		if err != nil {
			break
		}
		heights = append(heights, h)
		hashes = append(hashes, pow.BlockHashLE(h80))
	}
	if len(hashes) == 0 {
		return nil
	}
	bodies, err := c.Raw.GetInFileOrder(hashes)
	if err != nil || len(bodies) != len(heights) {
		return nil
	}
	out := make(map[int64][]byte, len(heights))
	for i, h := range heights {
		if len(bodies[i]) >= 80 {
			out[h] = bodies[i]
		}
	}
	return out
}

type utxoPrefetchView struct {
	m map[[36]byte]store.UtxoEntry
}

func (v utxoPrefetchView) Lookup(prevHash [32]byte, idx uint32) (consensus.PrevOut, bool) {
	if len(v.m) == 0 {
		return consensus.PrevOut{}, false
	}
	e, ok := v.m[store.UtxoOutpointKey(prevHash, idx)]
	if !ok {
		return consensus.PrevOut{}, false
	}
	return consensus.PrevOut{Value: e.Value, PkScript: e.PkScript, Height: e.Height, Coinbase: e.Coinbase}, true
}

func (v utxoPrefetchView) UnspentHeight(prevHash [32]byte, idx uint32) (int64, bool) {
	if len(v.m) == 0 {
		return 0, false
	}
	e, ok := v.m[store.UtxoOutpointKey(prevHash, idx)]
	if !ok {
		return 0, false
	}
	return e.Height, true
}

// prefetchHitsForBlock keeps only the prevouts this block spends. The window
// map also holds later blocks; staging those on every apply would copy them
// into the coin map once per block.
func prefetchHitsForBlock(all map[[36]byte]store.UtxoEntry, txs []*wire.Tx) map[[36]byte]store.UtxoEntry {
	if len(all) == 0 {
		return nil
	}
	out := make(map[[36]byte]store.UtxoEntry)
	for _, tx := range txs {
		if tx == nil || consensus.IsCoinbaseTx(tx) {
			continue
		}
		for i := range tx.Vin {
			k := store.UtxoOutpointKey(tx.Vin[i].PrevHash, tx.Vin[i].PrevIdx)
			if e, ok := all[k]; ok {
				out[k] = e
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// dropPrefetchedSpends removes inputs this block consumed. The window map is a
// snapshot from before the block was applied.
func dropPrefetchedSpends(all map[[36]byte]store.UtxoEntry, txs []*wire.Tx) {
	if len(all) == 0 {
		return
	}
	for _, tx := range txs {
		if tx == nil || consensus.IsCoinbaseTx(tx) {
			continue
		}
		for i := range tx.Vin {
			delete(all, store.UtxoOutpointKey(tx.Vin[i].PrevHash, tx.Vin[i].PrevIdx))
		}
	}
}

// prefetchStoredBodies reads chainstate inputs for a height window in one batch.
// Outputs created inside the window are not on disk yet; ConnectBlock resolves
// those from the UTXO cache after the creating block is applied.
func prefetchStoredBodies(utxo *store.UtxoCache, bodies map[int64][]byte) map[[36]byte]store.UtxoEntry {
	if utxo == nil || len(bodies) < 2 {
		return nil
	}
	parsed := make([][]*wire.Tx, 0, len(bodies))
	minH := int64(1 << 62)
	maxH := int64(-1)
	for h, raw := range bodies {
		if len(raw) < 80 {
			continue
		}
		if h < minH {
			minH = h
		}
		if h > maxH {
			maxH = h
		}
		txs, err := wire.ParseBlockTxs(raw)
		if err != nil {
			continue
		}
		parsed = append(parsed, txs)
	}
	keys := collectPrefetchKeys(parsed)
	if len(keys) == 0 {
		return nil
	}
	if consensus.ScriptChecksEnabledAtHeight(minH) || consensus.ScriptChecksEnabledAtHeight(maxH) {
		return utxo.PrefetchOutpoints(keys)
	}
	return utxo.PrefetchOutpointMeta(keys)
}

// collectPrefetchKeys lists prevouts that are not created by a tx in the same
// window. Coinbase inputs are skipped.
func collectPrefetchKeys(blocks [][]*wire.Tx) [][36]byte {
	created := make(map[[32]byte]struct{})
	for _, txs := range blocks {
		for _, tx := range txs {
			if tx == nil {
				continue
			}
			created[tx.TxHash()] = struct{}{}
		}
	}
	keys := make([][36]byte, 0, 64)
	seen := make(map[[36]byte]struct{})
	for _, txs := range blocks {
		for _, tx := range txs {
			if tx == nil || consensus.IsCoinbaseTx(tx) {
				continue
			}
			for i := range tx.Vin {
				in := &tx.Vin[i]
				if _, ok := created[in.PrevHash]; ok {
					continue
				}
				k := store.UtxoOutpointKey(in.PrevHash, in.PrevIdx)
				if _, ok := seen[k]; ok {
					continue
				}
				seen[k] = struct{}{}
				keys = append(keys, k)
			}
		}
	}
	return keys
}

func prefetchBlockInputs(utxo *store.UtxoCache, txs []*wire.Tx, height int64) utxoPrefetchView {
	if utxo == nil || len(txs) == 0 {
		return utxoPrefetchView{}
	}
	inBlock := make(map[[32]byte]struct{}, len(txs))
	for _, tx := range txs {
		if tx == nil {
			continue
		}
		inBlock[tx.TxHash()] = struct{}{}
	}
	keys := make([][36]byte, 0, 16)
	for _, tx := range txs {
		if tx == nil || consensus.IsCoinbaseTx(tx) {
			continue
		}
		for i := range tx.Vin {
			in := &tx.Vin[i]
			if _, ok := inBlock[in.PrevHash]; ok {
				continue
			}
			keys = append(keys, store.UtxoOutpointKey(in.PrevHash, in.PrevIdx))
		}
	}
	if len(keys) == 0 {
		return utxoPrefetchView{}
	}
	if consensus.ScriptChecksEnabledAtHeight(height) {
		return utxoPrefetchView{m: utxo.PrefetchOutpoints(keys)}
	}
	return utxoPrefetchView{m: utxo.PrefetchOutpointMeta(keys)}
}

// tryReconnectAround re-runs ConnectBlock for stored blocks near height when bodies caught up (out-of-order fetch).
func (c *BlockStoreCtx) tryReconnectAround(height int64) {
	if c == nil || c.Journal == nil || c.Raw == nil || c.TxIndex == nil {
		return
	}
	if ShouldDeferConnectForBodyDownload(c) {
		return
	}
	tip, err := c.Journal.TipHeight()
	if err != nil {
		return
	}
	lo := height
	if lo > blockReconnectWindow {
		lo = height - blockReconnectWindow
	}
	// The window is entirely above the next connect height. Loading those bodies
	// and running script checks cannot move chainActive.
	if c.Utxo != nil {
		if tip := c.Utxo.TipHeight(); tip >= 0 && lo > tip+1 {
			return
		}
	}
	hi := height + blockReconnectWindow
	if hi > tip {
		hi = tip
	}
	for h := lo; h <= hi; h++ {
		if !c.hasAncestorBlockBodies(h) {
			continue
		}
		h80, err := c.Journal.ReadHeaderAt(h)
		if err != nil {
			continue
		}
		if !store.HasStoredBodyAtHeight(c.Journal, c.Raw, h, c.chainNet()) {
			continue
		}
		id := pow.BlockHashLE(h80)
		raw, err := c.Raw.Get(id)
		if err != nil {
			continue
		}
		if err := c.tryConnectBlockPayloadRaw(raw, h); err != nil {
			applog.Line("block", fmt.Sprintf("reconnect height %d: %v", h, err))
			continue
		}
		c.noteBlockStoredAt(h)
	}
}
