// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"strconv"
	"sync"
	"time"

	"dogego/applog"
	"dogego/store"
)

var ibdUtxoSnapshotSave struct {
	mu              sync.Mutex
	lastSavedHeight int64 // last *durable* flushed tip (not in-memory)
	lastSavedAt     time.Time
	lastStartedAt   time.Time // when an async flush was last kicked off
}

// utxoFlushMaxAge bounds how much ConnectBlock work can sit only in RAM near tip.
const utxoFlushMaxAge = 5 * time.Minute

// utxoFlushMaxAgeDeep bounds loss during deep connect catch-up (Core-like).
const utxoFlushMaxAgeDeep = 15 * time.Minute

// utxoFlushDeepHeightInterval forces a durable flush every N heights during deep lag.
const utxoFlushDeepHeightInterval int64 = 65536

var connectCatchUpRunning sync.Mutex // held for duration of one catch-up tick (non-reentrant)

// InitIBDUtxoSnapshotFromTip seeds snapshot dedup from a durable/flushed tip (startup).
func InitIBDUtxoSnapshotFromTip(tip int64) {
	if tip < 0 {
		return
	}
	ibdUtxoSnapshotSave.mu.Lock()
	if tip > ibdUtxoSnapshotSave.lastSavedHeight {
		ibdUtxoSnapshotSave.lastSavedHeight = tip
	}
	if ibdUtxoSnapshotSave.lastSavedAt.IsZero() {
		ibdUtxoSnapshotSave.lastSavedAt = time.Now()
	}
	ibdUtxoSnapshotSave.mu.Unlock()
}

// noteDurableUtxoCheckpoint records a successful flush tip for dedup + manifest.
func noteDurableUtxoCheckpoint(bs *BlockStoreCtx, utxo *store.UtxoCache, chainDir string, durable int64) {
	if durable < 0 {
		return
	}
	ibdUtxoSnapshotSave.mu.Lock()
	if durable > ibdUtxoSnapshotSave.lastSavedHeight {
		ibdUtxoSnapshotSave.lastSavedHeight = durable
	}
	ibdUtxoSnapshotSave.lastSavedAt = time.Now()
	ibdUtxoSnapshotSave.mu.Unlock()
	caughtUpUtxoSnapshotSave.mu.Lock()
	if durable > caughtUpUtxoSnapshotSave.lastHeight {
		caughtUpUtxoSnapshotSave.lastHeight = durable
	}
	caughtUpUtxoSnapshotSave.lastAt = time.Now()
	caughtUpUtxoSnapshotSave.mu.Unlock()
	if chainDir != "" {
		saveChainActiveManifestFor(bs, utxo, chainDir)
	}
	applog.Line("utxo", "chainstate checkpoint durable through height "+strconv.FormatInt(durable, 10))
}

// onUtxoSnapshotAsyncDone updates durable markers only after a successful flush.
func onUtxoSnapshotAsyncDone(bs *BlockStoreCtx, utxo *store.UtxoCache, chainDir string, err error) {
	if err != nil {
		applog.Line("utxo", "chainstate checkpoint flush failed: "+err.Error())
		return
	}
	if utxo == nil {
		return
	}
	durable := durableUtxoTipHeight(utxo)
	if durable < 0 {
		return
	}
	noteDurableUtxoCheckpoint(bs, utxo, chainDir, durable)
}

// utxoFlushDueByAge reports whether the time-based cadence asks for a flush now.
func utxoFlushDueByAge(lastSavedAt time.Time, now time.Time, maxAge time.Duration) bool {
	if lastSavedAt.IsZero() {
		return false
	}
	return now.Sub(lastSavedAt) >= maxAge
}

// MaybeSaveIBDUtxoSnapshot persists chainstate when chainActive advances (connect catch-up).
// Durable tip / manifest advance only after flush commit (Core FlushStateToDisk model).
func MaybeSaveIBDUtxoSnapshot(bs *BlockStoreCtx, utxo *store.UtxoCache, chainDir string, height int64) {
	if utxo == nil || chainDir == "" || height <= 0 {
		return
	}
	// Bulk rewind/replay has its own spill cadence; do not stack a second full Flush.
	if utxo.InBulkReplay() {
		return
	}
	lag := ConnectCatchUpLag(bs, utxo)
	deepLag := lag > 8192
	interval := int64(256)
	maxAge := utxoFlushMaxAge
	if bs != nil && BodiesBehindHeaders(bs) && height < 50_000 {
		interval = 128
	}
	if bs != nil && bs.IBDOptimize && BodiesBehindHeaders(bs) {
		interval = 1024
		if height < 50_000 {
			interval = 512
		}
	}
	if deepLag {
		interval = utxoFlushDeepHeightInterval
		maxAge = utxoFlushMaxAgeDeep
		if bs != nil && bs.IBDOptimize && lag > 100_000 {
			interval = utxoFlushDeepHeightInterval
		}
	} else if lag > 8192 {
		interval = 4096
		if bs != nil && bs.IBDOptimize {
			interval = 8192
		}
	}
	if bs != nil && bs.DbCacheMB >= 2048 && !deepLag {
		if interval < 2048 {
			interval = 2048
		}
		if bs.DbCacheMB >= 8192 && interval < 4096 {
			interval = 4096
		}
	}
	overBudget := false
	if bs != nil && bs.DbCacheMB > 0 {
		budget := int64(bs.DbCacheMB) * 1024 * 1024
		if utxo.ApproxMemoryBytes() >= budget {
			overBudget = true
		}
	}
	ibdUtxoSnapshotSave.mu.Lock()
	lastSaved := ibdUtxoSnapshotSave.lastSavedHeight
	lastSavedAt := ibdUtxoSnapshotSave.lastSavedAt
	if lastSavedAt.IsZero() {
		ibdUtxoSnapshotSave.lastSavedAt = time.Now()
		lastSavedAt = ibdUtxoSnapshotSave.lastSavedAt
	}
	lastStarted := ibdUtxoSnapshotSave.lastStartedAt
	ibdUtxoSnapshotSave.mu.Unlock()
	if height <= lastSaved {
		return
	}
	dueByAge := utxoFlushDueByAge(lastSavedAt, time.Now(), maxAge)
	// Prefer durable flushed tip for the height interval during deep lag.
	flushBase := lastSaved
	if fh := utxo.FlushedTipHeight(); fh >= 0 && fh > flushBase {
		flushBase = fh
	}
	if !overBudget && !dueByAge && height-flushBase < interval {
		return
	}
	if !BodiesAlignedForUtxoSnapshot(bs, utxo) {
		return
	}
	path := store.UtxoSnapshotPath(chainDir)
	if shouldSkipUtxoSnapshotDowngrade(path, height) {
		return
	}
	// Avoid kicking another start while one is in flight or just started.
	if store.UtxoSnapshotSaveInFlight() {
		return
	}
	if !lastStarted.IsZero() && time.Since(lastStarted) < 30*time.Second {
		return
	}
	why := "interval"
	if dueByAge {
		why = "age " + maxAge.String()
	} else if overBudget {
		why = "dbcache budget"
	}
	started, err := utxo.SaveSnapshotAsync(path, func(saveErr error) {
		onUtxoSnapshotAsyncDone(bs, utxo, chainDir, saveErr)
	})
	if err != nil {
		applog.Line("utxo", "IBD utxo snapshot save: "+err.Error())
		return
	}
	if !started {
		return
	}
	ibdUtxoSnapshotSave.mu.Lock()
	ibdUtxoSnapshotSave.lastStartedAt = time.Now()
	ibdUtxoSnapshotSave.mu.Unlock()
	applog.Line("utxo", "IBD utxo snapshot save started through height "+strconv.FormatInt(height, 10)+" ("+why+")")
}

var caughtUpUtxoSnapshotSave struct {
	mu         sync.Mutex
	lastHeight int64
	lastAt     time.Time
	lastStart  time.Time
}

// MaybeSaveCaughtUpUtxoSnapshot persists chainstate during caught-up solo operation.
// Manifest / lastHeight advance only after flush commit.
func MaybeSaveCaughtUpUtxoSnapshot(bs *BlockStoreCtx, utxo *store.UtxoCache, chainDir string) {
	if bs == nil || utxo == nil || chainDir == "" || BodiesBehindHeaders(bs) {
		return
	}
	if ConnectCatchUpLag(bs, utxo) > 0 {
		return
	}
	h := utxo.TipHeight()
	if h < 0 || !BodiesAlignedForUtxoSnapshot(bs, utxo) {
		return
	}
	caughtUpUtxoSnapshotSave.mu.Lock()
	defer caughtUpUtxoSnapshotSave.mu.Unlock()
	if h == caughtUpUtxoSnapshotSave.lastHeight {
		return
	}
	if caughtUpUtxoSnapshotSave.lastHeight >= 0 && time.Since(caughtUpUtxoSnapshotSave.lastAt) < utxoFlushMaxAge {
		return
	}
	if store.UtxoSnapshotSaveInFlight() {
		return
	}
	if !caughtUpUtxoSnapshotSave.lastStart.IsZero() && time.Since(caughtUpUtxoSnapshotSave.lastStart) < 30*time.Second {
		return
	}
	path := store.UtxoSnapshotPath(chainDir)
	started, err := utxo.SaveSnapshotAsync(path, func(saveErr error) {
		onUtxoSnapshotAsyncDone(bs, utxo, chainDir, saveErr)
	})
	if err != nil {
		applog.Line("utxo", "caught-up utxo snapshot save: "+err.Error())
		return
	}
	if !started {
		return
	}
	caughtUpUtxoSnapshotSave.lastStart = time.Now()
	applog.Line("utxo", "caught-up utxo snapshot save started through height "+strconv.FormatInt(h, 10))
}

// catchUpNearTipContiguous walks a contiguous cursor that is sitting a short
// distance behind a chain that is already connected. Stall recovery only did
// this every 45s, so each new block looked like a download hole.
func catchUpNearTipContiguous(bs *BlockStoreCtx) {
	if bs == nil || bs.Journal == nil || bs.Utxo == nil {
		return
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return
	}
	active := bs.Utxo.TipHeight()
	if active < 0 || tip-active > connectLiveTipTolerance {
		return
	}
	cont := bs.ContiguousRawHeight()
	if cont < 0 || tip-cont <= connectLiveTipTolerance {
		return
	}
	if tip-cont > 8192 {
		return
	}
	bs.extendContiguousIfNextStored()
	if bs.Utxo.TipHeight() >= tip {
		if c := bs.ContiguousRawHeight(); c >= tip {
			bs.NoteTrustedContiguousFloor(c)
		}
	}
}

// startConnectCatchUpWorker replays ConnectBlock for stored bodies while chainActive lags during IBD.
// Core keeps validation active alongside block download; the main P2P read loop can starve periodic catch-up.
func startConnectCatchUpWorker(ctx context.Context, bs *BlockStoreCtx, utxo *store.UtxoCache) {
	if bs == nil || utxo == nil {
		return
	}
	go func() {
		// Post-restart burst after UTXO snapshot restore (lag can appear seconds after worker start).
		go func() {
			deadline := time.Now().Add(3 * time.Minute)
			for time.Now().Before(deadline) {
				if bs == nil || utxo == nil {
					time.Sleep(500 * time.Millisecond)
					continue
				}
				// The regular worker connects alongside download. Reserve the large
				// startup burst for post-download replay so it cannot monopolize I/O.
				if bodiesBehindForConnect(bs) {
					time.Sleep(2 * time.Second)
					continue
				}
				if ShouldDeferConnectForHeaderCatchUp(bs) {
					time.Sleep(500 * time.Millisecond)
					continue
				}
				if ConnectCatchUpLag(bs, utxo) >= 2048 {
					if connectCatchUpRunning.TryLock() {
						runConnectCatchUpStartupBurst(bs, utxo)
						connectCatchUpRunning.Unlock()
					}
					return
				}
				time.Sleep(time.Second)
			}
		}()
		interval := 100 * time.Millisecond
		var lastPressureFlush time.Time
		var lastGapStall int64 = -1
		var gapStallSince time.Time
		for {
			noteChainstateConnectOwnsDisk(connectHoldBulkReplay(bs))
			// Near the tip, a body can be on disk while the contiguous cursor
			// waits for stall recovery (45s). Walk it now so the next block is
			// not treated as a download hole.
			catchUpNearTipContiguous(bs)
			// Deep chainstate catch-up owns the disk: do not idle behind wallet history.
			if WalletCatchUpOwnsDisk() && !connectHoldBulkReplay(bs) {
				timer := time.NewTimer(500 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				continue
			} else if bodiesBehindForConnect(bs) {
				// chainActive follows the contiguous body frontier, but only with the
				// I/O getdata is not using. Sample stored blk/min and pace accordingly.
				connectBudgetObserve(bs)
				interval = connectBudgetPollInterval()
			} else {
				connectBudgetReset()
				interval = 100 * time.Millisecond
			}
			// Missing body below a soft contiguous tip: spinning every 100ms burns
			// CPU/GC on small hosts and freezes RPC. Back off while the gap fetch runs.
			if gap := ConnectBodyGapHeight(bs); gap >= 0 {
				if gap != lastGapStall {
					lastGapStall = gap
					gapStallSince = time.Now()
				}
				if time.Since(gapStallSince) > 500*time.Millisecond {
					interval = 2 * time.Second
				}
			} else {
				lastGapStall = -1
				gapStallSince = time.Time{}
			}
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			// Spill only what this worker can reclaim: the coin working set. Hard RSS
			// on a small host is mostly fixed caches (block cache, locators, header
			// index); flushing every 100 ms tick and skipping connect while the
			// governor sat at hard held tip blocks unconnected for minutes (live:
			// NUCBOX 2026-11-07, 10 blocks stored but waiting 3 min).
			overCoins := utxo.BudgetBytes() > 0 && utxo.ApproxMemoryBytes() > utxo.BudgetBytes()
			if (HeapOverLimit() || currentRAMPressureLevel() >= 2) && overCoins && utxo.DiskBacked() &&
				time.Since(lastPressureFlush) >= 30*time.Second {
				lastPressureFlush = time.Now()
				_ = utxo.Flush()
			}
			if HeapOverLimit() && overCoins {
				continue
			}
			if !connectCatchUpRunning.TryLock() {
				continue
			}
			runConnectCatchUpOnce(bs, utxo)
			connectCatchUpRunning.Unlock()
		}
	}()
	applog.Line("utxo", "connect catch-up worker started (Core-style: budgeted ConnectBlock runs alongside body download)")
}

// startConnectGapFetchWorker asks peers for bodies Connect cannot load below a soft
// contiguous tip. The primary read loop also polls this, but under RAM thrash that
// loop stalls inside GC and the gap never gets a getdata. This worker keeps asking.
func startConnectGapFetchWorker(ctx context.Context, bs *BlockStoreCtx) {
	if bs == nil {
		return
	}
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if ConnectBodyGapHeight(bs) < 0 {
				continue
			}
			s := activeRawSync.Load()
			if s == nil {
				continue
			}
			s.fetchConnectGapBelowCoverage(bs, nil, currentLivePeerMgr(nil))
		}
	}()
}

// startIBDConnectWorkers runs connect catch-up as soon as blockStore/UTXO are ready (Core: validation alongside download).
func startIBDConnectWorkers(ctx context.Context, bs *BlockStoreCtx, utxo *store.UtxoCache, quarantineOnStartup bool) {
	if bs == nil || utxo == nil {
		return
	}
	// An in-memory UTXO cache never flushes (maybeFlush no-ops when db==nil). Connecting
	// mainnet from a failed chainstate open would retain ~20 GiB of coins and thrash the host.
	if !utxo.DiskBacked() {
		applog.Line("utxo", "refusing connect catch-up: chainstate is not disk-backed (ConnectBlock would retain the full UTXO set in RAM)")
		return
	}
	startConnectCatchUpWorker(ctx, bs, utxo)
	startSpentCoinSweep(ctx, bs, utxo)
	startConnectGapFetchWorker(ctx, bs)
	startReplayRampWorker(ctx, bs)
	if quarantineOnStartup {
		go rebuildUtxoFromStoredBodiesAfterQuarantine(bs, utxo)
	}
}
