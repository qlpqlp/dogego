// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/diskspace"
	"dogego/mempressure"
	"dogego/mining"
	"dogego/pow"
	"dogego/rpc"
	"dogego/store"
	"dogego/wallet"
)

// LiveFeed serves dashboard API responses from a background refresh loop so sync never blocks HTTP.
type LiveFeed struct {
	mu sync.RWMutex

	summaryJSON []byte
	p2pJSON     []byte
	mempoolJSON []byte
	liveJSON    []byte

	analyticsJSON []byte

	chainStatsJSON []byte
	chainStatsAt   time.Time

	chainDataDir string

	refreshing   atomic.Bool
	p2pBusy      atomic.Bool
	p2pBusySince atomic.Int64 // unix nano; watchdog when P2PSnapshot blocks
	// HTTP handlers read these without taking f.mu during IBD marshal.
	summaryAtomic atomic.Value // []byte
	liveAtomic    atomic.Value // []byte
	p2pAtomic     atomic.Value // []byte
	lastHeavyAt   atomic.Int64
	// summaryBuild, when set, replaces BuildSummaryMap (tests).
	summaryBuild func(StartConfig) (map[string]any, error)

	// contRate* estimates blk/min from contiguous tip movement when ibd_progress is missing.
	contRateHeight int64
	contRateAt     time.Time
	// connectRate* estimates chainActive blk/min so the overview does not keep a
	// rate captured at the start of a slow summary rebuild.
	connectRateHeight int64
	connectRateAt     time.Time
}

const (
	liveOverlayInterval    = 750 * time.Millisecond // was 250ms; UI polls already refresh
	liveOverlayIntervalIBD = 1500 * time.Millisecond
	liveHeavyIBDInterval   = 20 * time.Second
	// liveP2POverlayTimeout bounds commitLiveP2P. Unbounded P2PSnapshot blocked forever
	// during IBD lock contention, leaving /api/live on zeroed disk bootstrap (peers=0).
	liveP2POverlayTimeout = 5 * time.Second
	liveP2PBusyWatchdog   = 12 * time.Second
)

// StartLiveFeed runs periodic refresh until ctx is cancelled. interval should be ~500ms-1s during IBD.
func StartLiveFeed(ctx context.Context, cfg StartConfig, interval time.Duration) *LiveFeed {
	f := &LiveFeed{chainDataDir: strings.TrimSpace(cfg.ChainDataDir)}
	if interval <= 0 {
		interval = 750 * time.Millisecond
	}
	f.bootstrapLiveIfEmpty(cfg)
	go f.loop(ctx, cfg, interval)
	return f
}

func liveOverlayPeriod(cfg StartConfig) time.Duration {
	if liveIBDActive(cfg) {
		return liveOverlayIntervalIBD
	}
	return liveOverlayInterval
}

// mempoolJSONForLive always carries the real pool (Core serves getrawmempool in every
// sync state). While headers or bodies are still catching up the row limit is smaller so
// the live tick stays cheap; the pool itself is tiny during IBD anyway because tx inv
// requests are off until the tip is near.
func mempoolJSONForLive(cfg StartConfig) []byte {
	limit := 200
	if liveIBDActive(cfg) {
		limit = 50
	}
	return marshalMempoolLiveOverlay(cfg, limit)
}

// marshalMempoolLiveOverlay is a cheap snapshot (txid/size only) so the 750ms
// overlay can refresh the mempool table without walking fees every tick.
func marshalMempoolLiveOverlay(cfg StartConfig, limit int) []byte {
	pool := cfg.Pool
	if pool == nil {
		b, _ := json.Marshal(map[string]any{"loaded": false})
		return b
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	entries, err := pool.SortedMemPoolVerbose()
	if err != nil {
		b, _ := json.Marshal(map[string]any{"loaded": true, "error": err.Error(), "size": pool.Count()})
		return b
	}
	n := len(entries)
	shown := entries
	if n > limit {
		shown = entries[:limit]
	}
	rows := make([]map[string]any, 0, len(shown))
	for _, e := range shown {
		rows = append(rows, map[string]any{
			"txid": e.TxID, "size": e.Size, "vsize": e.VSize, "depends": e.Depends,
		})
	}
	b, _ := json.Marshal(map[string]any{
		"loaded":                true,
		"paused":                pool.Paused(),
		"size":                  pool.Count(),
		"bytes":                 pool.TotalBytes(),
		"mempool_sequence":      int64(pool.ChangeSequence()),
		"transactions":          rows,
		"transactions_total":    n,
		"transactions_returned": len(rows),
		"dogego_live_overlay":   true,
	})
	return b
}

func marshalMempoolDetail(cfg StartConfig, limit int) []byte {
	b, _ := json.Marshal(MempoolDetailForAPIWithStore(cfg.Pool, limit, cfg.EffectiveFile, cfg.OrphanCount, cfg.OrphanTxIDs, cfg.ActiveTxIndex(), cfg.ActiveRawBlocks(), utxoCacheLive(cfg), 0, cfg.OrphanTxSizes))
	return b
}

func (f *LiveFeed) loop(ctx context.Context, cfg StartConfig, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	overlay := time.NewTicker(liveOverlayPeriod(cfg))
	defer overlay.Stop()
	f.refresh(cfg)
	f.lastHeavyAt.Store(time.Now().UnixNano())
	lastOverlayPeriod := liveOverlayPeriod(cfg)
	for {
		if p := liveOverlayPeriod(cfg); p != lastOverlayPeriod {
			overlay.Reset(p)
			lastOverlayPeriod = p
		}
		select {
		case <-ctx.Done():
			return
		case <-overlay.C:
			f.publishLiveProgress(cfg)
		case <-tick.C:
			if liveIBDActive(cfg) {
				last := time.Unix(0, f.lastHeavyAt.Load())
				if !last.IsZero() && time.Since(last) < liveHeavyIBDInterval {
					f.publishLiveProgress(cfg)
					continue
				}
			}
			f.refresh(cfg)
			f.lastHeavyAt.Store(time.Now().UnixNano())
		}
	}
}

// liveConnectCatchUp is true while stored bodies are far ahead of chainActive.
// Body download can already be finished, so the header-vs-contiguous IBD check
// stays false and the heavy summary rebuild would otherwise run on every tick.
func liveConnectCatchUp(cfg StartConfig) bool {
	if cfg.SyncSnapshot == nil {
		return false
	}
	s := cfg.SyncSnapshot()
	if s.ContiguousRaw < 0 || s.ChainActive < 0 {
		return false
	}
	return s.ContiguousRaw-s.ChainActive > 512
}

func liveIBDActive(cfg StartConfig) bool {
	if liveConnectCatchUp(cfg) {
		return true
	}
	if cfg.ActiveJournal() == nil {
		return false
	}
	tip, _, err := journalTipForDashboard(cfg.ActiveJournal())
	if err != nil || tip < 0 {
		return false
	}
	cont := contiguousHeightForAPI(cfg)
	if rpc.IsIBDExitLatched() {
		if cont < 0 {
			return false
		}
		return tip-cont > 2016
	}
	if cont < 0 {
		return tip > 64
	}
	return tip-cont > 64
}

func (f *LiveFeed) buildSummary(cfg StartConfig) (map[string]any, error) {
	if f != nil && f.summaryBuild != nil {
		return f.summaryBuild(cfg)
	}
	return BuildSummaryMap(cfg)
}

func (f *LiveFeed) refresh(cfg StartConfig) {
	// One BuildSummaryMap at a time. The old 12s timeout returned while the
	// goroutine kept running, so IBD + a busy dashboard stacked dozens of
	// full-chain summaries until the process died (~15 GB RSS).
	if !f.refreshing.CompareAndSwap(false, true) {
		f.publishLiveProgress(cfg)
		return
	}

	started := time.Now()
	applog.Debug("ui", "summary_refresh start")
	done := make(chan struct{})
	go func() {
		defer func() {
			f.refreshing.Store(false)
			close(done)
		}()
		// The summary reads nearly every store. A store closed by shutdown must
		// cost one dashboard frame, not the process and its chainstate flush.
		defer func() {
			if r := recover(); r != nil {
				applog.Line("ui", fmt.Sprintf("dashboard summary aborted: %v", r))
			}
		}()
		sum, err := f.buildSummary(cfg)
		f.commitRefresh(cfg, sum, err)
	}()
	select {
	case <-done:
		applog.Debug("ui", "summary_refresh done ms="+strconv.Itoa(int(time.Since(started).Milliseconds())))
	case <-time.After(12 * time.Second):
		applog.Debug("ui", "summary_refresh timeout_12s (live overlay continues; build still single-flight)")
		f.publishLiveProgress(cfg)
	}
}

func (f *LiveFeed) commitRefresh(cfg StartConfig, sum map[string]any, sumErr error) {
	var sumB, p2pB, mpB []byte
	if sumErr == nil {
		// The build may have taken tens of seconds; refresh tip/contiguous so the
		// heavy commit never publishes an older tip than the overlay just did.
		f.patchLiveTipAndContiguous(sum, cfg)
		refreshDownloadProgressFields(sum)
		overlayResourcePressure(sum)
		sumB, _ = json.Marshal(sum)
	} else {
		f.mu.RLock()
		prevSummary := f.summaryJSON
		prevP2P := f.p2pJSON
		prevMempool := f.mempoolJSON
		f.mu.RUnlock()
		if len(prevSummary) > 0 {
			var snap map[string]any
			if json.Unmarshal(prevSummary, &snap) == nil {
				live := map[string]any{
					"ok":            true,
					"summary":       snap,
					"summary_stale": true,
					"summary_error": sumErr.Error(),
				}
				if len(prevP2P) > 0 {
					var p2 map[string]any
					if json.Unmarshal(prevP2P, &p2) == nil {
						live["p2p"] = p2
					}
				}
				if len(prevMempool) > 0 {
					var mp any
					if json.Unmarshal(prevMempool, &mp) == nil {
						live["mempool"] = mp
					}
				}
				liveB, _ := json.Marshal(live)
				f.publishCachedJSON(nil, nil, nil, liveB)
				return
			}
		}
	}
	if cfg.P2PSnapshot != nil {
		var snap map[string]any
		if s := p2PSnapshotWithTimeout(cfg.P2PSnapshot); s != nil {
			snap = s
		} else if live := applySessionCountsToSnap(nil, cfg); live != nil {
			snap = live
		} else {
			snap = peerCountSnapFromRPC(cfg)
		}
		if snapLooksColdDialing(snap) {
			snap = enrichP2PSnapFromRPC(cfg, snap)
		}
		snap = applySessionCountsToSnap(snap, cfg)
		if snap != nil {
			delete(snap, "from_disk_snapshot")
			storeP2PSnapshotCache(snap)
			p2pB, _ = json.Marshal(snap)
		}
	} else {
		p2pB, _ = json.Marshal(map[string]any{"wired": false})
	}
	mpB = mempoolJSONForLive(cfg)
	live := map[string]any{"ok": sumErr == nil}
	if sumErr == nil {
		clearSummaryStaleFlags(sum)
		ApplyUILoadingFlags(sum, false)
		live["summary"] = sum
		sumB, _ = json.Marshal(sum)
	} else {
		live["summary_error"] = sumErr.Error()
	}
	if len(p2pB) > 0 {
		var p2 map[string]any
		if json.Unmarshal(p2pB, &p2) == nil {
			live["p2p"] = p2
		}
	}
	if len(mpB) > 0 {
		var mp any
		if json.Unmarshal(mpB, &mp) == nil {
			live["mempool"] = mp
		}
	}
	// Keep fat analytics off the /api/live hot path (see commitLiveP2P).
	liveB, _ := json.Marshal(live)

	f.publishCachedJSON(sumB, p2pB, mpB, liveB)

	if sumErr == nil && sum != nil {
		dir := f.chainDataDir
		if dir == "" {
			dir = strings.TrimSpace(cfg.ChainDataDir)
		}
		f.mu.RLock()
		analyticsCopy := append([]byte(nil), f.analyticsJSON...)
		f.mu.RUnlock()
		go f.persistSnapshotAsync(dir, sum, p2pB, mpB, analyticsCopy)
	}
}

// publishLiveProgress updates the dashboard from the body checkpoint and a live P2P
// snapshot without waiting for BuildSummaryMap (which can block for minutes on perfile IBD).
func (f *LiveFeed) publishLiveProgress(cfg StartConfig) {
	f.patchSummaryTipFromManifest(cfg)
	f.bootstrapLiveIfEmpty(cfg)
	// Always refresh contiguous height on the published summary even when a P2P overlay
	// is already in flight - otherwise a hung snapshot left the dock frozen on stale rates
	// until the tab was reopened (live: seconds_since_progress stuck while IBD continued).
	f.patchLiveContiguousOnly(cfg)
	if !f.tryBeginP2POverlay() {
		return
	}
	go func() {
		defer f.endP2POverlay()
		f.commitLiveP2P(cfg)
	}()
}

func (f *LiveFeed) tryBeginP2POverlay() bool {
	if f.p2pBusy.CompareAndSwap(false, true) {
		f.p2pBusySince.Store(time.Now().UnixNano())
		return true
	}
	// Force-clear only after the watchdog if the overlay goroutine never returned
	// (panic/hung enrich). Do not start a second P2PSnapshot while one may still run.
	since := f.p2pBusySince.Load()
	if since > 0 && time.Since(time.Unix(0, since)) >= liveP2PBusyWatchdog {
		f.p2pBusy.Store(false)
		f.p2pBusySince.Store(0)
		if f.p2pBusy.CompareAndSwap(false, true) {
			f.p2pBusySince.Store(time.Now().UnixNano())
			return true
		}
	}
	return false
}

// patchLiveRuntimeFlags refreshes summary fields that are plain in-memory reads. During IBD a
// full BuildSummaryMap only runs every liveHeavyIBDInterval (and is skipped entirely while one
// is still in flight), so anything not patched here keeps serving the value the last heavy
// rebuild - or the disk snapshot - happened to capture. That is how /api/summary ended up
// reporting mining_active=false while the solo miner was demonstrably running.
func patchLiveRuntimeFlags(sum map[string]any, cfg StartConfig) {
	if sum == nil {
		return
	}
	sum["mine_requested"] = cfg.MineRequested
	sum["mining_active"] = cfg.MiningActive != nil && cfg.MiningActive.Load()
	nm := strings.ToLower(strings.TrimSpace(cfg.NodeMode))
	sum["embedded_analytics_sidecar"] = analyticsSidecarLive(cfg)
	sum["analytics_enabled"] = nm != "spv" && cfg.EffectiveFile.EmbeddedAnalyticsEnabled()
	sum["tx_index_enabled"] = nm != "spv" && !cfg.EffectiveFile.NoTxIndex
	attachTxIndexThrough(sum, cfg)
	hr, total, found := mining.Snapshot()
	sum["mining_hashrate_hs"] = hr
	sum["mining_hashes_total"] = total
	sum["mining_blocks_found"] = found
	applyMiningPayoutSummary(sum, cfg)
}

func applyMiningPayoutSummary(sum map[string]any, cfg StartConfig) {
	if sum == nil || cfg.MiningPayout == nil {
		return
	}
	addr, source := cfg.MiningPayout()
	addr = strings.TrimSpace(addr)
	source = strings.TrimSpace(source)
	if addr == "" {
		return
	}
	sum["mining_payout"] = addr
	sum["mining_payout_source"] = source
}

// refreshCaughtUpSyncFields drops a stale IBD snapshot once live tip, stored
// bodies, and chainActive are near each other. The heavy summary (or a SoftSeed
// clamp) can leave ibd_active / headers_ahead=591 / forward_ibd_stalled on
// /api/live after the overlay has already patched heights to the tip.
func refreshCaughtUpSyncFields(sum map[string]any) {
	refreshDownloadProgressFields(sum)
	if sum == nil {
		return
	}
	if sum["ibd_active"] == true || sum["initialblockdownload"] == true {
		return
	}
	if line, _ := sum["dogego_sync_status"].(string); strings.HasPrefix(line, "Catching up headers") ||
		strings.HasPrefix(line, "Synchronizing blocks") {
		if health, _ := sum["dogego_sync_health"].(string); health == "healthy" || health == "syncing" {
			sum["dogego_sync_status"] = "Up to date"
			sum["sync_status_line"] = "Up to date"
		}
	}
}

// patchLiveTipAndContiguous writes the current header tip, tip age and contiguous
// body height into sum. Both the per-second overlay and the heavy BuildSummaryMap
// commit go through here so every published /api/summary carries the same,
// newest, view of "where is the tip". Before this the heavy build captured these
// at its start and published them 30-60 s later, so the dashboard stepped back
// one or two blocks after every new block and then jumped forward again (live:
// tip 6403018 → 6403016 → 6403018, contiguous 6403642 → 6403508).
func (f *LiveFeed) patchLiveTipAndContiguous(sum map[string]any, cfg StartConfig) {
	if sum == nil {
		return
	}
	if j := cfg.ActiveJournal(); j != nil {
		if tip, hash, ok := j.DashboardTip(); ok && tip >= 0 {
			sum["tip_height"] = tip
			sum["header_count"] = tip + 1
			if hash != "" {
				sum["best_hash"] = hash
			}
			if nTime := j.TipTimeUnix(); nTime > 0 {
				sum["dogego_header_tip_time"] = nTime
				sum["dogego_header_tip_age_sec"] = headerTipAgeSec(nTime)
			}
		}
	}
	cont := contiguousHeightForAPI(cfg)
	if cont >= 0 {
		sum["contiguous_raw_height"] = cont
		sum["dogego_contiguous_raw_height"] = cont
		if f != nil {
			f.noteContiguousRate(sum, cont)
		}
	}
	patchLiveChainActive(f, sum, cfg)
}

// patchLiveContiguousOnly updates summary contiguous fields from the journal tip without
// waiting on BuildP2PUISnapshot (keeps /api/live moving under IBD lock pressure).
func (f *LiveFeed) patchLiveContiguousOnly(cfg StartConfig) {
	f.mu.RLock()
	prevSum := append([]byte(nil), f.summaryJSON...)
	prevLive := append([]byte(nil), f.liveJSON...)
	f.mu.RUnlock()
	var sum map[string]any
	if len(prevSum) > 0 {
		_ = json.Unmarshal(prevSum, &sum)
	}
	if sum == nil {
		sum = map[string]any{}
	}
	f.patchLiveTipAndContiguous(sum, cfg)
	patchLiveRuntimeFlags(sum, cfg)
	attachLiveWalletFields(sum, cfg)
	refreshDownloadProgressFields(sum)
	clearSummaryStaleFlags(sum)
	applySyncGateFields(sum)
	// Never republish a captured p2p/mempool blob here - that raced commitLiveP2P and
	// glued the bootstrap from_disk_snapshot (peers=0) over live peer counts forever.
	// Do publish a newer session-count or mempool-count read: those are lock-light and
	// are the only update while P2PSnapshot / getpeerinfo are stuck on chainstate.
	var liveB []byte
	f.mu.RLock()
	curP2P := append([]byte(nil), f.p2pJSON...)
	curMP := append([]byte(nil), f.mempoolJSON...)
	f.mu.RUnlock()
	var p2 map[string]any
	if len(curP2P) > 0 {
		_ = json.Unmarshal(curP2P, &p2)
	}
	var p2pB []byte
	if healed := applySessionCountsToSnap(p2, cfg); sessionSnapRicher(p2, healed) {
		delete(healed, "from_disk_snapshot")
		overlayP2PProgressOnSummary(sum, healed)
		if b, err := json.Marshal(healed); err == nil {
			p2pB = b
			p2 = healed
			storeP2PSnapshotCache(healed)
		}
	}
	var mp map[string]any
	if len(curMP) > 0 {
		_ = json.Unmarshal(curMP, &mp)
	}
	var mpB []byte
	if cfg.Pool != nil {
		mp, mpB = refreshLiveMempoolCounts(cfg.Pool, mp, sum)
	}
	sumB, _ := json.Marshal(sum)
	if len(prevLive) > 0 {
		var live map[string]any
		if json.Unmarshal(prevLive, &live) == nil && live != nil {
			live["summary"] = sum
			live["ok"] = true
			delete(live, "from_disk_snapshot")
			delete(live, "summary_stale")
			if p2 != nil {
				delete(p2, "from_disk_snapshot")
				live["p2p"] = p2
			}
			if mp != nil {
				live["mempool"] = mp
			}
			liveB, _ = json.Marshal(live)
		}
	}
	f.publishCachedJSON(sumB, p2pB, mpB, liveB)
}

func (f *LiveFeed) endP2POverlay() {
	f.p2pBusy.Store(false)
	f.p2pBusySince.Store(0)
}

func (f *LiveFeed) commitLiveP2P(cfg StartConfig) {
	var snap map[string]any
	if cfg.P2PSnapshot != nil {
		snap = p2PSnapshotWithTimeoutDur(cfg.P2PSnapshot, liveP2POverlayTimeout)
		if snap == nil {
			// Prefer last full snap (with ibd_progress) over a peer-count-only RPC stub.
			// Cap cache age so a hung overlay cannot freeze seconds_since_progress for minutes.
			if cached := cachedP2PSnapshot(2 * time.Minute); cached != nil && cached["from_disk_snapshot"] != true {
				snap = cached
			}
		}
	}
	if snap == nil || snapLooksColdDialing(snap) {
		// Session counts do not take the chainstate lock. Prefer them over getpeerinfo,
		// which times out while connect is busy and otherwise paints 0 peers.
		if live := applySessionCountsToSnap(nil, cfg); live != nil {
			if snap != nil && snap["ibd_progress"] != nil {
				live["ibd_progress"] = snap["ibd_progress"]
			}
			snap = live
		}
	}
	if snap == nil {
		// Full P2P snapshot can block on IBD locks; still publish peer counts from getpeerinfo
		// so the dock is not stuck on cold-start zeros while /api/peers already shows links.
		snap = peerCountSnapFromRPC(cfg)
	}
	if snap == nil {
		snap = minimalDialingP2PSnap()
	}
	// Never let a cold-start dialing stub replace a recent live IBD snap (assist/relay
	// downloading while getpeerinfo is empty or timed out).
	if snapLooksColdDialing(snap) {
		if cached := cachedP2PSnapshot(2 * time.Minute); cached != nil &&
			cached["from_disk_snapshot"] != true && !snapLooksColdDialing(cached) {
			snap = cached
		}
	}
	if snapLooksColdDialing(snap) {
		snap = enrichP2PSnapFromRPC(cfg, snap)
	}
	snap = applySessionCountsToSnap(snap, cfg)
	if snap != nil {
		delete(snap, "from_disk_snapshot")
		storeP2PSnapshotCache(snap)
	}
	p2pB, _ := json.Marshal(snap)
	if snap == nil {
		p2pB = nil
	}
	// Fat mempool detail during IBD/RAM pressure froze hosts when the Web UI stayed open.
	mpB := mempoolJSONForLive(cfg)

	f.mu.RLock()
	prevSum := append([]byte(nil), f.summaryJSON...)
	f.mu.RUnlock()

	var sum map[string]any
	if len(prevSum) > 0 {
		_ = json.Unmarshal(prevSum, &sum)
	}
	if sum == nil {
		sum = map[string]any{}
	}
	if cont := contiguousHeightForAPI(cfg); cont >= 0 {
		sum["contiguous_raw_height"] = cont
		sum["dogego_contiguous_raw_height"] = cont
	}
	var p2 map[string]any
	liveProgress := false
	if len(p2pB) > 0 && json.Unmarshal(p2pB, &p2) == nil {
		overlayP2PProgressOnSummary(sum, p2)
		liveProgress = p2PHasLiveProgress(p2) || p2PHasLiveConnections(p2)
	}
	if cont := contiguousHeightForAPI(cfg); cont >= 0 {
		f.noteContiguousRate(sum, cont)
		refreshDownloadProgressFields(sum)
	}
	if cfg.StorageSummary != nil {
		if st := cfg.StorageSummary(); st != nil {
			mergeStorageSummary(sum, st)
		}
	}
	// Full BuildSummaryMap may still be deferred during IBD, but contiguous height +
	// ibd_progress overlays are live - clear disk-snapshot flags so the sync dock
	// stops showing "Updating… / last known data" while rates advance.
	if liveProgress || contHeightFromSummary(sum) >= 0 {
		clearSummaryStaleFlags(sum)
		if line, _ := sum["sync_status_line"].(string); strings.Contains(line, "last known data") {
			if h, _ := sum["dogego_sync_status"].(string); h != "" {
				sum["sync_status_line"] = h
			} else if act, _ := sum["dogego_sync_activity"].(map[string]any); act != nil {
				if h, _ := act["headline"].(string); h != "" {
					sum["sync_status_line"] = h
					sum["dogego_sync_status"] = h
				} else {
					delete(sum, "sync_status_line")
				}
			} else {
				delete(sum, "sync_status_line")
			}
		}
	}
	// Overlay can leave dogego_header_tip_time and tip age from an older heavy
	// build. Read the live header so the dashboard does not show a multi-hour
	// tip time after the chain has already moved.
	f.patchLiveTipAndContiguous(sum, cfg)
	refreshCaughtUpSyncFields(sum)
	overlayResourcePressure(sum)
	warming := sum["warming_up"] == true
	ApplyUILoadingFlags(sum, warming)
	if sum["dogego_ui_loading_phase"] == "body_reconcile" && !summaryHasLiveSyncWork(sum) {
		sum["warming_up"] = true
	}
	sumB, _ := json.Marshal(sum)
	live := map[string]any{
		"ok":                 true,
		"summary":            sum,
		"from_disk_snapshot": false,
	}
	if sum["warming_up"] == true {
		live["warming_up"] = true
	}
	// Envelope summary_stale means "full summary build pending", not frozen IBD metrics.
	if !liveProgress {
		live["summary_stale"] = true
	}
	if p2 != nil {
		live["p2p"] = p2
	} else if len(p2pB) == 0 {
		// Drop stale disk-bootstrap p2p from the envelope when the live snap timed out.
		delete(live, "p2p")
	}
	if len(mpB) > 0 {
		var mp any
		if json.Unmarshal(mpB, &mp) == nil {
			live["mempool"] = mp
			if m, ok := mp.(map[string]any); ok {
				if n, ok := summaryInt64(m["size"]); ok && n >= 0 {
					sum["mempool_txs"] = n
					if seq, ok := summaryInt64(m["mempool_sequence"]); ok && seq >= 0 {
						sum["mempool_sequence"] = seq
					}
					if nb, ok := summaryInt64(m["bytes"]); ok && nb >= 0 {
						sum["mempool_bytes"] = nb
					}
					if b, err := json.Marshal(sum); err == nil {
						sumB = b
						live["summary"] = sum
					}
				}
			}
		}
	}
	// Do not embed analytics_summary here - full Analytics payloads are 100KB-1MB and
	// re-parsing them on every 250-400ms /api/live poll freezes the dashboard (logs stall too).
	liveB, _ := json.Marshal(live)
	f.publishCachedJSON(sumB, p2pB, mpB, liveB)
}

func asJSONBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return append([]byte(nil), b...)
}

// minimalDialingP2PSnap is the fallback when full P2PSnapshot/RPC are unavailable during startup.
func minimalDialingP2PSnap() map[string]any {
	return map[string]any{
		"wired":                true,
		"peer_dialing":         true,
		"warming_up":           true,
		"connections_outbound": 0,
		"connections_inbound":  0,
		"connections_total":    0,
		"health":               "starting",
		"health_message":       "Connecting to the network…",
		"dogego_sync_activity": map[string]any{
			"headline": "Connecting to peers",
			"detail":   "Dialing DNS seeds and addrbook - block and header sync start after the first handshakes.",
		},
	}
}

func peerSessionCounts(cfg StartConfig) (inbound, outbound, total int, ok bool) {
	if cfg.PeerSessionCounts == nil {
		return 0, 0, 0, false
	}
	inbound, outbound, total = cfg.PeerSessionCounts()
	if inbound < 0 {
		inbound = 0
	}
	if outbound < 0 {
		outbound = 0
	}
	if total < inbound+outbound {
		total = inbound + outbound
	}
	if inbound+outbound <= 0 && total <= 0 {
		return 0, 0, 0, false
	}
	return inbound, outbound, total, true
}

// applySessionCountsToSnap replaces a cold 0-peer dialing stub with live session
// counts. A full snapshot that already has peers is left alone.
func applySessionCountsToSnap(snap map[string]any, cfg StartConfig) map[string]any {
	inN, outN, total, ok := peerSessionCounts(cfg)
	if !ok {
		return snap
	}
	if snap == nil || snapLooksColdDialing(snap) {
		base := map[string]any{
			"wired":                true,
			"peer_dialing":         false,
			"warming_up":           false,
			"connections_outbound": outN,
			"connections_inbound":  inN,
			"connections_total":    total,
			"health":               "ok",
			"health_message":       fmt.Sprintf("%d outbound, %d inbound.", outN, inN),
			"dogego_sync_activity": map[string]any{
				"headline": "Syncing with peers",
				"detail":   fmt.Sprintf("%d outbound, %d inbound.", outN, inN),
			},
		}
		if snap != nil {
			for _, k := range []string{"ibd_progress", "contiguous_block_height", "primary_peer", "p2p_connectivity"} {
				if snap[k] != nil {
					base[k] = snap[k]
				}
			}
		}
		return base
	}
	_, outSnap, totalSnap := p2pSnapConnectionCounts(snap)
	if outSnap > 0 || totalSnap > 0 {
		return snap
	}
	out := cloneStringAnyMap(snap)
	out["connections_outbound"] = outN
	out["connections_inbound"] = inN
	out["connections_total"] = total
	out["peer_dialing"] = false
	if out["warming_up"] == true {
		out["warming_up"] = false
	}
	if act, okAct := out["dogego_sync_activity"]; okAct && p2pActivityLooksColdStart(act) {
		out["dogego_sync_activity"] = map[string]any{
			"headline": "Syncing with peers",
			"detail":   fmt.Sprintf("%d outbound, %d inbound.", outN, inN),
		}
	}
	if h, _ := out["health"].(string); h == "" || h == "starting" {
		out["health"] = "ok"
	}
	return out
}

func sessionSnapRicher(prev, next map[string]any) bool {
	if next == nil {
		return false
	}
	_, prevOut, prevTotal := p2pSnapConnectionCounts(prev)
	_, nextOut, nextTotal := p2pSnapConnectionCounts(next)
	if nextTotal > prevTotal || nextOut > prevOut {
		return true
	}
	if prev != nil && prev["peer_dialing"] == true && next["peer_dialing"] != true && nextTotal > 0 {
		return true
	}
	return false
}

// refreshLiveMempoolCounts writes pool size onto the summary and the live mempool
// object without walking every transaction. Returns nil bytes when nothing changed
// so a busy overlay cannot republish a stale size-0 blob over a live pool.
func refreshLiveMempoolCounts(pool interface {
	Count() int
	TotalBytes() int
	ChangeSequence() uint64
	Paused() bool
}, mp map[string]any, sum map[string]any) (map[string]any, []byte) {
	if pool == nil {
		return mp, nil
	}
	n := pool.Count()
	nbytes := pool.TotalBytes()
	seq := int64(pool.ChangeSequence())
	if sum != nil {
		sum["mempool_txs"] = n
		sum["mempool_bytes"] = nbytes
		sum["mempool_sequence"] = seq
	}
	if mp != nil && mp["dogego_counts_fresh"] == true {
		cn, cok := summaryInt64(mp["size"])
		cb, bok := summaryInt64(mp["bytes"])
		cs, sok := summaryInt64(mp["mempool_sequence"])
		if cok && bok && sok && cn == int64(n) && cb == int64(nbytes) && cs == seq {
			return mp, nil
		}
	}
	if mp == nil {
		mp = map[string]any{}
	} else {
		mp = cloneStringAnyMap(mp)
	}
	mp["loaded"] = true
	mp["size"] = n
	mp["bytes"] = nbytes
	mp["mempool_sequence"] = seq
	mp["paused"] = pool.Paused()
	mp["dogego_live_overlay"] = true
	mp["dogego_counts_fresh"] = true
	rows, hasRows := transactionRows(mp["transactions"])
	if n == 0 {
		mp["transactions"] = []any{}
		mp["transactions_total"] = 0
		mp["transactions_returned"] = 0
		delete(mp, "dogego_counts_only")
	} else if hasRows && len(rows) == n {
		delete(mp, "dogego_counts_only")
	} else {
		delete(mp, "transactions")
		mp["dogego_counts_only"] = true
		mp["transactions_total"] = n
	}
	b, err := json.Marshal(mp)
	if err != nil {
		return mp, nil
	}
	return mp, b
}

func transactionRows(v any) ([]any, bool) {
	switch rows := v.(type) {
	case []any:
		return rows, true
	case []map[string]any:
		out := make([]any, len(rows))
		for i := range rows {
			out[i] = rows[i]
		}
		return out, true
	default:
		return nil, false
	}
}

func snapLooksColdDialing(snap map[string]any) bool {
	if snap == nil {
		return true
	}
	if snap["ibd_progress"] != nil {
		return false
	}
	_, out, total := p2pSnapConnectionCounts(snap)
	if out > 0 || total > 0 {
		return false
	}
	if dialing, _ := snap["peer_dialing"].(bool); !dialing {
		return false
	}
	if act, ok := snap["dogego_sync_activity"]; ok && !p2pActivityLooksColdStart(act) {
		return false
	}
	return true
}

// peerCountSnapFromRPC builds a minimal live P2P snap from getpeerinfo when the full
// node P2PSnapshot is blocked. Keeps Overview/dock peer counts moving during IBD.
func peerCountSnapFromRPC(cfg StartConfig) map[string]any {
	if cfg.RPCInvoke == nil {
		return minimalDialingP2PSnap()
	}
	rpcOut, timedOut := invokeRPCWithTimeout(cfg.RPCInvoke, "getpeerinfo", nil, 1500*time.Millisecond)
	if timedOut || rpcOut == nil {
		return minimalDialingP2PSnap()
	}
	if errObj, ok := rpcOut["error"].(map[string]interface{}); ok && errObj != nil {
		return minimalDialingP2PSnap()
	}
	res := rpcOut["result"]
	if res == nil {
		return minimalDialingP2PSnap()
	}
	peers := normalizePeerInfoResult(res)
	inN, outN := peerDirectionCounts(peers)
	if inN+outN <= 0 {
		return minimalDialingP2PSnap()
	}
	return map[string]any{
		"wired":                true,
		"peer_dialing":         false,
		"connections_outbound": outN,
		"connections_inbound":  inN,
		"connections_total":    inN + outN,
		"health":               "ok",
		"health_message":       fmt.Sprintf("P2P active with %d outbound sync connection(s).", outN),
	}
}

// peerCountsFromGetPeerInfo returns live inbound/outbound counts from getpeerinfo.
func peerCountsFromGetPeerInfo(cfg StartConfig) (inbound, outbound int, ok bool) {
	if cfg.RPCInvoke == nil {
		return 0, 0, false
	}
	rpcOut, timedOut := invokeRPCWithTimeout(cfg.RPCInvoke, "getpeerinfo", nil, 1500*time.Millisecond)
	if timedOut || rpcOut == nil {
		return 0, 0, false
	}
	if errObj, okErr := rpcOut["error"].(map[string]interface{}); okErr && errObj != nil {
		return 0, 0, false
	}
	res := rpcOut["result"]
	if res == nil {
		return 0, 0, false
	}
	inN, outN := peerDirectionCounts(normalizePeerInfoResult(res))
	if inN+outN <= 0 {
		return 0, 0, false
	}
	return inN, outN, true
}

func p2pSnapConnectionCounts(snap map[string]any) (inbound, outbound, total int) {
	if snap == nil {
		return 0, 0, 0
	}
	inbound, _ = p2pCountField(snap["connections_inbound"])
	outbound, _ = p2pCountField(snap["connections_outbound"])
	total, haveTotal := p2pCountField(snap["connections_total"])
	if !haveTotal || total <= 0 {
		total = inbound + outbound
	}
	if outbound > 0 || total > 0 {
		return inbound, outbound, total
	}
	assist, _ := p2pCountField(snap["block_assist_connections"])
	hdr, _ := p2pCountField(snap["dedicated_header_connections"])
	relay, _ := p2pCountField(snap["connections_outbound_relay"])
	rebuilt := assist + hdr + relay
	if primary, _ := snap["primary_peer"].(string); primary != "" && !strings.HasPrefix(strings.TrimSpace(primary), "(") {
		rebuilt++
	}
	if rebuilt > outbound {
		outbound = rebuilt
		if total < outbound+inbound {
			total = outbound + inbound
		}
	}
	return inbound, outbound, total
}

func p2pCountField(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int32:
		return int(x), true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	default:
		return 0, false
	}
}

// enrichP2PSnapFromRPC merges getpeerinfo counts when the node P2PSnapshot under-reports
// connections during block-assist IBD (snapshot returns peer_dialing/0 while RPC lists peers).
func enrichP2PSnapFromRPC(cfg StartConfig, snap map[string]any) map[string]any {
	if snap == nil {
		snap = peerCountSnapFromRPC(cfg)
	}
	if snap == nil {
		return nil
	}
	inSnap, outSnap, totalSnap := p2pSnapConnectionCounts(snap)
	out := snap
	changed := false

	// Only hit getpeerinfo when the snap still looks empty - calling it on every
	// /api/live|/api/p2p request under IBD stalls the HTTP handlers and freezes the UI.
	needRPC := outSnap == 0 && totalSnap == 0
	if needRPC {
		inRPC, outRPC, rpcOK := peerCountsFromGetPeerInfo(cfg)
		if rpcOK && (outRPC > outSnap || inRPC > inSnap) {
			out = cloneStringAnyMap(snap)
			changed = true
			if outRPC > outSnap {
				out["connections_outbound"] = outRPC
				outSnap = outRPC
			}
			if inRPC > inSnap {
				out["connections_inbound"] = inRPC
				inSnap = inRPC
			}
			outTotal := inRPC + outRPC
			if cur, have := p2pCountField(out["connections_total"]); !have || cur < outTotal {
				out["connections_total"] = outTotal
			}
		}
	}
	// Keep assist counts and IBD rates when this snap is a peer-count-only fallback.
	if cached := cachedP2PSnapshot(2 * time.Minute); cached != nil {
		for _, k := range []string{
			"ibd_progress", "contiguous_block_height", "ibd_sync_lanes",
			"block_assist_active", "block_assist_connections", "dedicated_header_connections",
			"block_assist_peers", "sync_outbound_includes_assist",
		} {
			if out[k] == nil && cached[k] != nil {
				if !changed {
					out = cloneStringAnyMap(out)
					changed = true
				}
				out[k] = cached[k]
			}
		}
	}
	if !changed {
		out = cloneStringAnyMap(out)
		changed = true
	}
	healP2PSnapConnectionCounts(out)
	_, outSnap, _ = p2pSnapConnectionCounts(out)
	if outSnap > 0 || inSnap > 0 {
		out["peer_dialing"] = false
		delete(out, "warming_up")
		delete(out, "from_disk_snapshot")
		if h, _ := out["health"].(string); h == "" || h == "starting" {
			out["health"] = "ok"
			out["health_message"] = fmt.Sprintf("P2P active with %d outbound sync connection(s).", outSnap)
		}
		// RPC/dialing stubs leave "Connecting to peers" forever; replace once peers are live.
		if act, _ := out["dogego_sync_activity"].(map[string]any); act != nil {
			if h, _ := act["headline"].(string); h == "Connecting to peers" || h == "" {
				out["dogego_sync_activity"] = map[string]any{
					"headline": "Syncing blocks",
					"detail":   fmt.Sprintf("%d peer(s) connected - downloading and verifying block bodies.", outSnap),
				}
			}
		} else {
			out["dogego_sync_activity"] = map[string]any{
				"headline": "Syncing blocks",
				"detail":   fmt.Sprintf("%d peer(s) connected - downloading and verifying block bodies.", outSnap),
			}
		}
	}
	if !changed {
		return snap
	}
	return out
}

func storeJSONAtomic(dst *atomic.Value, b []byte) {
	if dst == nil || len(b) == 0 {
		return
	}
	dst.Store(asJSONBytes(b))
}

func (f *LiveFeed) publishCachedJSON(sumB, p2pB, mpB, liveB []byte) {
	sumB = asJSONBytes(sumB)
	p2pB = asJSONBytes(p2pB)
	mpB = asJSONBytes(mpB)
	liveB = asJSONBytes(liveB)
	f.mu.Lock()
	if len(sumB) > 0 {
		f.summaryJSON = sumB
	}
	if len(p2pB) > 0 {
		f.p2pJSON = p2pB
	}
	if len(mpB) > 0 {
		f.mempoolJSON = mpB
	}
	if len(liveB) > 0 {
		f.liveJSON = liveB
	}
	f.mu.Unlock()
	storeJSONAtomic(&f.summaryAtomic, sumB)
	storeJSONAtomic(&f.p2pAtomic, p2pB)
	storeJSONAtomic(&f.liveAtomic, liveB)
}

func p2PHasLiveProgress(p2p map[string]any) bool {
	if p2p == nil {
		return false
	}
	fromDisk := p2p["from_disk_snapshot"] == true
	if fromDisk {
		if p2p["peer_dialing"] == true || p2p["warming_up"] == true {
			return true
		}
		if act, ok := p2p["dogego_sync_activity"]; ok && act != nil {
			return true
		}
		return p2PHasLiveConnections(p2p)
	}
	if p2p["peer_dialing"] == true || p2p["warming_up"] == true {
		return true
	}
	if prog, _ := p2p["ibd_progress"].(map[string]any); prog != nil {
		return true
	}
	if _, ok := p2p["ibd_progress"].(map[string]interface{}); ok {
		return true
	}
	if act, ok := p2p["dogego_sync_activity"]; ok && act != nil {
		return true
	}
	if _, ok := p2p["contiguous_block_height"]; ok {
		return true
	}
	return p2PHasLiveConnections(p2p)
}

// p2PHasLiveConnections is true when outbound/assist counts show an active sync mesh.
func p2PHasLiveConnections(p2p map[string]any) bool {
	if p2p == nil || p2p["from_disk_snapshot"] == true {
		return false
	}
	toInt := func(v any) (int, bool) {
		switch x := v.(type) {
		case int:
			return x, true
		case int32:
			return int(x), true
		case int64:
			return int(x), true
		case float64:
			return int(x), true
		default:
			return 0, false
		}
	}
	if n, ok := toInt(p2p["connections_outbound"]); ok && n > 0 {
		return true
	}
	if n, ok := toInt(p2p["block_assist_connections"]); ok && n > 0 {
		return true
	}
	if n, ok := toInt(p2p["connections_total"]); ok && n > 0 {
		return true
	}
	return false
}

func contHeightFromSummary(sum map[string]any) int64 {
	if sum == nil {
		return -1
	}
	for _, key := range []string{"contiguous_raw_height", "dogego_contiguous_raw_height"} {
		switch v := sum[key].(type) {
		case int64:
			if v >= 0 {
				return v
			}
		case int:
			if v >= 0 {
				return int64(v)
			}
		case float64:
			if v >= 0 {
				return int64(v)
			}
		}
	}
	return -1
}

// overlayResourcePressure always refreshes disk/RAM banners on live summary paths
// (full BuildSummaryMap is often deferred during IBD).
func overlayResourcePressure(sum map[string]any) {
	if sum == nil {
		return
	}
	dp := diskspace.Current()
	sum["dogego_disk_pressure"] = dp
	if dp.Active {
		sum["dogego_disk_pressure_warning"] = dp.Message
	} else {
		delete(sum, "dogego_disk_pressure_warning")
	}
	ram := mempressure.Current()
	sum["dogego_ram_pressure"] = ram
	if ram.Active {
		sum["dogego_ram_pressure_warning"] = ram.Message
	} else {
		delete(sum, "dogego_ram_pressure_warning")
	}
}

func overlayP2PProgressOnSummary(sum, p2p map[string]any) {
	if sum == nil || p2p == nil {
		return
	}
	// Cold disk bootstrap must not paint last-session peers/rates or clear "stale".
	if p2p["from_disk_snapshot"] == true {
		sum["connections_out"] = 0
		sum["connections_in"] = 0
		sum["connections"] = 0
		if p2p["peer_dialing"] == true || p2p["dogego_sync_activity"] != nil {
			clearSummaryStaleFlags(sum)
			if act, ok := p2p["dogego_sync_activity"]; ok && act != nil {
				sum["dogego_sync_activity"] = act
				if m, ok := act.(map[string]any); ok {
					if h, _ := m["headline"].(string); h != "" {
						sum["dogego_sync_status"] = h
						sum["sync_status_line"] = h
					}
				}
			}
		}
		return
	}
	// Live P2P overlay replaces disk-snapshot paint even when BuildSummaryMap is deferred.
	if p2PHasLiveProgress(p2p) {
		clearSummaryStaleFlags(sum)
	}
	// Connection counts live on the P2P snapshot and must refresh even when
	// BuildSummaryMap is deferred during IBD (otherwise Overview/Analytics stay at 0
	// peers while the node is actively dialing).
	overlayP2PConnectionCounts(sum, p2p)
	// Live peer advertised tip must refresh even when BuildSummaryMap is deferred during IBD;
	// otherwise peer_start_height freezes and tip-follow / Overview think the network stalled.
	if v, ok := summaryInt64(p2p["peer_start_height"]); ok && v > 0 {
		prev, _ := summaryInt64(sum["peer_start_height"])
		if v > prev {
			sum["peer_start_height"] = v
		}
	}
	if v, ok := p2p["header_catch_up_pending"].(bool); ok {
		sum["dogego_header_catch_up_pending"] = v
	}
	if act, ok := p2p["dogego_sync_activity"]; ok && act != nil {
		sum["dogego_sync_activity"] = act
		if m, ok := act.(map[string]any); ok {
			if h, _ := m["headline"].(string); h != "" {
				sum["dogego_sync_status"] = h
				sum["sync_status_line"] = h
			}
			if age, ok := summaryInt64(m["header_tip_age_sec"]); ok && age >= 0 {
				sum["dogego_header_tip_age_sec"] = age
			}
		}
	}
	if h, ok := p2p["contiguous_block_height"].(float64); ok && h >= 0 {
		sum["contiguous_raw_height"] = h
		sum["dogego_contiguous_raw_height"] = h
	} else if h, ok := p2p["contiguous_block_height"].(int64); ok && h >= 0 {
		sum["contiguous_raw_height"] = h
		sum["dogego_contiguous_raw_height"] = h
	} else if h, ok := p2p["contiguous_block_height"].(int); ok && h >= 0 {
		sum["contiguous_raw_height"] = h
		sum["dogego_contiguous_raw_height"] = h
	}
	prog, _ := p2p["ibd_progress"].(map[string]any)
	if prog == nil {
		if p, ok := p2p["ibd_progress"].(map[string]interface{}); ok {
			prog = p
		}
	}
	if prog == nil {
		refreshDownloadProgressFields(sum)
		applySyncGateFields(sum)
		return
	}
	if v, ok := prog["blocks_per_minute"]; ok {
		sum["blocks_per_minute"] = v
	}
	if v, ok := prog["headers_per_minute"]; ok {
		sum["headers_per_minute"] = v
		sum["dogego_headers_per_minute"] = v
	}
	if v, ok := prog["contiguous_blocks_per_minute"]; ok {
		sum["contiguous_blocks_per_minute"] = v
		sum["dogego_contiguous_blocks_per_minute"] = v
	}
	if v, ok := prog["frontier_hole_height"]; ok {
		sum["frontier_hole_height"] = v
		sum["dogego_frontier_hole_height"] = v
	}
	if v, ok := prog["raw_blocks_in_flight_ahead"]; ok {
		sum["raw_blocks_in_flight_ahead"] = v
		sum["dogego_raw_blocks_in_flight_ahead"] = v
	}
	if v, ok := prog["hole_blocked_sec"]; ok {
		// Always refresh (including 0) so a prior blocked window does not stick on the dock.
		sum["hole_blocked_sec"] = v
		sum["dogego_hole_blocked_sec"] = v
	} else {
		delete(sum, "hole_blocked_sec")
		delete(sum, "dogego_hole_blocked_sec")
	}
	if v, ok := prog["in_flight_batches"]; ok {
		sum["in_flight_batches"] = v
	}
	if v, ok := prog["lowest_missing_height"]; ok {
		sum["lowest_missing_height"] = v
	}
	if v, ok := prog["contiguous_raw_height"]; ok {
		if nv, nOK := jsonFloat(v); nOK && nv >= 0 {
			cur, cOK := jsonFloat(sum["contiguous_raw_height"])
			// A cold 0 must not wipe a real frontier. Any other live hole wins,
			// including a rewind: keeping the higher number left the dashboard on
			// a 6.26M checkpoint while download was at 3.57M.
			if cOK && cur > 1024 && nv == 0 {
				// keep
			} else {
				sum["contiguous_raw_height"] = v
				sum["dogego_contiguous_raw_height"] = v
			}
		}
	}
	if v, ok := prog["max_blocks_in_transit_per_peer"]; ok {
		sum["dogego_max_blocks_in_transit_per_peer"] = v
	}
	// Report the live adaptive timeout (not the 64s body-IBD max alias).
	if v, ok := prog["block_stalling_timeout_sec"]; ok {
		sum["dogego_block_stalling_timeout_sec"] = v
	}
	if v, ok := prog["lane_in_flight"]; ok {
		sum["dogego_lane_in_flight"] = v
	}
	if v, ok := prog["sync_workers"]; ok {
		sum["sync_workers"] = v
	}
	if v, ok := prog["blocks_stored_ibd"]; ok {
		sum["blocks_stored_ibd"] = v
	}
	refreshDownloadProgressFields(sum)
	applySyncGateFields(sum)
}

func overlayP2PConnectionCounts(sum, p2p map[string]any) {
	if sum == nil || p2p == nil {
		return
	}
	toInt := func(v any) (int, bool) {
		switch x := v.(type) {
		case int:
			return x, true
		case int32:
			return int(x), true
		case int64:
			return int(x), true
		case float64:
			return int(x), true
		default:
			return 0, false
		}
	}
	// Never invent peer counts from a cold disk snapshot - last-session assist rows
	// would paint "N peers connected" before any dial succeeds.
	if p2p["from_disk_snapshot"] == true {
		sum["connections_out"] = 0
		sum["connections_in"] = 0
		sum["connections"] = 0
		return
	}
	healP2PSnapConnectionCounts(p2p)
	outN, haveOut := toInt(p2p["connections_outbound"])
	inN, haveIn := toInt(p2p["connections_inbound"])
	if haveOut {
		sum["connections_out"] = outN
	}
	if haveIn {
		sum["connections_in"] = inN
	}
	if haveOut || haveIn {
		outV, _ := toInt(sum["connections_out"])
		inV, _ := toInt(sum["connections_in"])
		sum["connections"] = outV + inV
	}
	if total, ok := toInt(p2p["connections_total"]); ok {
		if !haveOut && !haveIn {
			sum["connections_out"] = total
			sum["connections_in"] = 0
			sum["connections"] = total
		}
	}
	if v, ok := p2p["p2p_connectivity"].(string); ok && v != "" {
		sum["p2p_connectivity"] = v
	}
	if v, ok := p2p["health"].(string); ok && v != "" {
		sum["p2p_health"] = v
	}
	if v, ok := p2p["health_message"].(string); ok {
		sum["relay_note"] = v
	}
	if v, ok := p2p["inbound_hint"].(string); ok {
		sum["inbound_hint"] = v
	}
	if v, ok := p2p["initialblockdownload"].(bool); ok {
		sum["initialblockdownload"] = v
	}
}

// patchSummaryTipFromManifest bumps cached tip/body fields when BuildSummaryMap blocks.
// Header IBD used the segment manifest; body IBD must also read rawblocks_sync.json because
// headers are already at tip so the old early-return left the dashboard frozen.
func (f *LiveFeed) patchSummaryTipFromManifest(cfg StartConfig) {
	var headerTip int64 = -1
	var headerHash string
	contig := int64(-1)
	chainActive := int64(-1)
	walletHeight := int64(-1)
	liveAuthoritative := cfg.SyncSnapshot != nil
	if liveAuthoritative {
		snap := cfg.SyncSnapshot()
		headerTip = snap.Headers
		contig = snap.ContiguousRaw
		chainActive = snap.ChainActive
		walletHeight = snap.Wallet
		if j := cfg.ActiveJournal(); j != nil && headerTip >= 0 {
			if tip, err := j.TipHeight(); err == nil && tip == headerTip {
				headerHash, _ = j.BestBlockHashHex()
			} else if h80, err := j.ReadHeaderAt(headerTip); err == nil && len(h80) == 80 {
				headerHash = pow.BlockHashHex(h80)
			}
		}
	} else if j := cfg.ActiveJournal(); j != nil {
		if t, _, err := journalTipForDashboard(j); err == nil && t >= 0 {
			headerTip = t
			headerHash, _ = journalBestHashForDashboard(j)
		}
	}
	// Prefer in-memory contiguous - reading rawblocks_sync.json every overlay raced IBD
	// checkpoint writes on Windows and added I/O when the WebUI stayed open.
	if !liveAuthoritative && cfg.ContiguousRawHeight != nil {
		contig = cfg.ContiguousRawHeight()
	}
	if !liveAuthoritative && contig < 0 {
		dir := f.chainDataDir
		if dir == "" {
			dir = strings.TrimSpace(cfg.ChainDataDir)
		}
		if dir != "" {
			if cp, err := store.LoadRawBlockSyncCheckpoint(dir); err == nil && cp.ContiguousRawHeight >= 0 {
				contig = cp.ContiguousRawHeight
			}
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.summaryJSON) == 0 {
		return
	}
	var snap map[string]any
	if json.Unmarshal(f.summaryJSON, &snap) != nil {
		return
	}
	changed := false
	oldTip, hasTip := jsonFloat(snap["tip_height"])
	if headerTip >= 0 && (!hasTip || float64(headerTip) != oldTip) {
		snap["tip_height"] = headerTip
		snap["header_count"] = headerTip + 1
		if headerHash != "" {
			snap["best_hash"] = headerHash
		}
		changed = true
		if peerStart, ok := snap["peer_start_height"].(float64); ok && peerStart > float64(headerTip) {
			bodyPaused, _ := snap["dogego_body_ibd_header_paused"].(bool)
			if peerStart > float64(headerTip) {
				bodyPaused = false
			}
			if !bodyPaused {
				pct := int(float64(headerTip) / peerStart * 100)
				if pct > 100 {
					pct = 100
				}
				line := fmt.Sprintf("Synchronizing headers… %d%% (height %d / ~%d)", pct, headerTip, int64(peerStart))
				snap["sync_status_line"] = line
				snap["dogego_sync_status"] = line
			}
		}
	}
	oldCont, hasCont := snap["contiguous_raw_height"].(float64)
	liveContig := cfg.ContiguousRawHeight != nil && contig >= 0
	if contig >= 0 && (!hasCont || float64(contig) > oldCont || (liveContig && float64(contig) != oldCont)) {
		snap["contiguous_raw_height"] = contig
		snap["raw_blocks"] = contig + 1
		if tip, ok := jsonFloat(snap["tip_height"]); ok && tip > 0 {
			body := (float64(contig) + 1) / (tip + 1)
			snap["dogego_body_verification_progress"] = body
			paused, _ := snap["dogego_body_ibd_header_paused"].(bool)
			peerH := float64(0)
			if v, ok := snap["peer_start_height"].(float64); ok {
				peerH = v
			}
			if float64(contig) >= tip || peerH > tip {
				paused = false
				snap["dogego_body_ibd_header_paused"] = false
			}
			if paused {
				snap["verification_progress"] = body
				snap["sync_pct"] = body * 100
			}
		}
		changed = true
	}
	if liveAuthoritative {
		if old, ok := jsonFloat(snap["chain_active_height"]); !ok || old != float64(chainActive) {
			snap["chain_active_height"] = chainActive
			changed = true
		}
		if old, ok := jsonFloat(snap["wallet_index_height"]); !ok || old != float64(walletHeight) {
			snap["wallet_index_height"] = walletHeight
			changed = true
		}
		spendable := cfg.SyncSnapshot().WalletSpendable
		if old, ok := jsonFloat(snap["wallet_spendable_height"]); !ok || old != float64(spendable) {
			snap["wallet_spendable_height"] = spendable
			changed = true
		}
	}
	if !changed {
		return
	}
	// Never re-attach a cold disk-bootstrap P2P blob - that permanently paints peers=0
	// over live overlays whenever contiguous/tip advances.
	var liveP2 map[string]any
	if len(f.p2pJSON) > 0 {
		var p2 map[string]any
		if json.Unmarshal(f.p2pJSON, &p2) == nil && p2["from_disk_snapshot"] != true {
			liveP2 = p2
			if p2PHasLiveProgress(p2) || p2PHasLiveConnections(p2) {
				overlayP2PProgressOnSummary(snap, p2)
				clearSummaryStaleFlags(snap)
			}
		}
	}
	// Tip/contig movement is live chain data - drop "last known data" even before P2P lands.
	if contig >= 0 || headerTip >= 0 {
		clearSummaryStaleFlags(snap)
		if line, _ := snap["sync_status_line"].(string); strings.Contains(line, "last known data") {
			delete(snap, "sync_status_line")
			if _, ok := snap["dogego_sync_status"].(string); ok {
				delete(snap, "dogego_sync_status")
			}
		}
	}
	applySyncGateFields(snap)
	applyMempoolTipFlags(snap)
	if b, err := json.Marshal(snap); err == nil {
		f.summaryJSON = b
		storeJSONAtomic(&f.summaryAtomic, b)
		live := map[string]any{"ok": true, "summary": snap, "from_disk_snapshot": false}
		if liveP2 != nil {
			live["p2p"] = liveP2
			if p2PHasLiveProgress(liveP2) || p2PHasLiveConnections(liveP2) {
				live["summary"] = snap
			} else {
				live["summary_stale"] = true
			}
		} else {
			live["summary_stale"] = true
		}
		if len(f.mempoolJSON) > 0 {
			var mp any
			if json.Unmarshal(f.mempoolJSON, &mp) == nil {
				live["mempool"] = mp
			}
		}
		if liveB, err := json.Marshal(live); err == nil {
			f.liveJSON = liveB
			storeJSONAtomic(&f.liveAtomic, liveB)
		}
	}
}

func jsonFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	default:
		return 0, false
	}
}

// bootstrapLiveIfEmpty publishes a disk snapshot or minimal warming summary when liveJSON is empty.
func (f *LiveFeed) bootstrapLiveIfEmpty(cfg StartConfig) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.liveJSON) > 0 {
		return
	}
	dir := f.chainDataDir
	if dir == "" {
		dir = strings.TrimSpace(cfg.ChainDataDir)
	}
	if snap, err := loadDashboardSnapshot(dir); err == nil && snap != nil && snap.Summary != nil {
		sum := snap.Summary
		markSummaryFromDiskSnapshot(sum)
		sumB, _ := json.Marshal(sum)
		p2pB := snap.P2P
		if len(p2pB) == 0 {
			p2pB = []byte(`{"wired":false,"from_disk_snapshot":true}`)
		}
		mpB := snap.Mempool
		if len(mpB) == 0 {
			mpB = marshalMempoolDetail(cfg, 200)
		}
		live := map[string]any{
			"ok":                 true,
			"summary":            sum,
			"summary_stale":      true,
			"from_disk_snapshot": true,
		}
		var p2 map[string]any
		if json.Unmarshal(p2pB, &p2) == nil {
			zeroP2PLiveMetrics(p2)
			if pb, err := json.Marshal(p2); err == nil {
				p2pB = pb
			}
			live["p2p"] = p2
		}
		var mp any
		if json.Unmarshal(mpB, &mp) == nil {
			live["mempool"] = mp
		}
		if len(snap.AnalyticsSummary) > 0 {
			// Keep for disk snapshot restore of Analytics panel only - not on /api/live.
			if anB, err := json.Marshal(snap.AnalyticsSummary); err == nil {
				f.analyticsJSON = anB
			}
		}
		liveB, _ := json.Marshal(live)
		f.summaryJSON = asJSONBytes(sumB)
		f.p2pJSON = asJSONBytes(p2pB)
		f.mempoolJSON = asJSONBytes(mpB)
		f.liveJSON = asJSONBytes(liveB)
		storeJSONAtomic(&f.summaryAtomic, sumB)
		storeJSONAtomic(&f.p2pAtomic, p2pB)
		storeJSONAtomic(&f.liveAtomic, liveB)
		return
	}
	if cfg.ActiveJournal() == nil {
		return
	}
	sum := warmingSummaryFromManifest(cfg)
	if sum == nil {
		return
	}
	sumB, _ := json.Marshal(sum)
	mpB := marshalMempoolDetail(cfg, 200)
	p2pB := []byte(`{"wired":true,"peer_dialing":true,"warming_up":true}`)
	live := map[string]any{"ok": true, "summary": sum, "warming_up": true}
	if len(p2pB) > 0 {
		var p2 map[string]any
		if json.Unmarshal(p2pB, &p2) == nil {
			live["p2p"] = p2
		}
	}
	if len(mpB) > 0 {
		var mp any
		if json.Unmarshal(mpB, &mp) == nil {
			live["mempool"] = mp
		}
	}
	liveB, _ := json.Marshal(live)
	f.summaryJSON = asJSONBytes(sumB)
	f.p2pJSON = asJSONBytes(p2pB)
	f.mempoolJSON = asJSONBytes(mpB)
	f.liveJSON = asJSONBytes(liveB)
	storeJSONAtomic(&f.summaryAtomic, sumB)
	storeJSONAtomic(&f.p2pAtomic, p2pB)
	storeJSONAtomic(&f.liveAtomic, liveB)
}

func warmingSummaryFromManifest(cfg StartConfig) map[string]any {
	tip, cnt, err := journalTipForDashboard(cfg.ActiveJournal())
	if err != nil || tip < 0 {
		return nil
	}
	best, _ := journalBestHashForDashboard(cfg.ActiveJournal())
	cont := contiguousHeightForAPI(cfg)
	nm := strings.TrimSpace(cfg.NodeMode)
	if nm == "" {
		nm = "full"
	}
	peer := ""
	if cfg.PeerLabel != nil {
		peer = *cfg.PeerLabel
	}
	mp := 0
	if cfg.Pool != nil {
		mp = cfg.Pool.Count()
	}
	orphanTxs := 0
	if cfg.OrphanCount != nil {
		orphanTxs = cfg.OrphanCount()
	}
	sum := map[string]any{
		"chain":                  cfg.ChainDisplay,
		"network":                cfg.Network,
		"node_mode":              nm,
		"peer":                   peer,
		"tip_height":             tip,
		"header_count":           cnt,
		"best_hash":              best,
		"contiguous_raw_height":  cont,
		"mempool_txs":            mp,
		"dogego_orphan_tx_count": orphanTxs,
		"rpc_addr":               cfg.RPCAddr,
		"ibd_active":             true,
		"initialblockdownload":   true,
		"sync_status_line":       "Loading local data…",
		"dogego_sync_status":     "Loading local data…",
		"dogego_sync_health":     "forward_ibd_starting",
		"dogego_sync_ok":         true,
		"wallet_enabled":         walletLoaded(cfg),
		"wallet_rpc_ready":       walletRPCReady(cfg),
		"wallet_address_ready":   walletAddressReady(cfg),
		"wallet_address":         walletAddr(cfg.ActiveWallet()),
		"wallet_scanning":        cfg.WalletScanning != nil && cfg.WalletScanning(),
		"warming_up":             true,
	}
	attachLiveWalletFields(sum, cfg)
	mergeVersionFields(sum)
	if cont >= 0 && tip > cont {
		sum["blocks_behind_headers"] = tip - cont
	}
	ApplyUILoadingFlags(sum, true)
	return sum
}

func (f *LiveFeed) persistSnapshotAsync(chainDataDir string, sum map[string]any, p2pB, mpB, analyticsB []byte) {
	if chainDataDir == "" || sum == nil {
		return
	}
	snap := &dashboardSnapshotFile{
		TipHeight: tipHeightFromSummary(sum),
		Summary:   cloneSummaryMap(sum),
		P2P:       append([]byte(nil), p2pB...),
		Mempool:   append([]byte(nil), mpB...),
	}
	clearSummaryStaleFlags(snap.Summary)
	clearUILoading(snap.Summary)
	if len(analyticsB) > 0 {
		var an map[string]any
		if json.Unmarshal(analyticsB, &an) == nil {
			snap.AnalyticsSummary = an
		}
	}
	_ = saveDashboardSnapshot(chainDataDir, snap)
}

func cloneSummaryMap(sum map[string]any) map[string]any {
	if sum == nil {
		return nil
	}
	b, err := json.Marshal(sum)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

// PatchWalletEncryptionStatus updates cached /api/summary wallet lock fields immediately
// after walletpassphrase / walletlock so the dashboard does not keep showing "Locked"
// until the next full BuildSummaryMap (often deferred during IBD).
func (f *LiveFeed) PatchWalletEncryptionStatus(w *wallet.Disk) {
	if f == nil || w == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.summaryJSON) == 0 {
		return
	}
	var sum map[string]any
	if json.Unmarshal(f.summaryJSON, &sum) != nil || sum == nil {
		return
	}
	attachWalletEncryptionStatus(sum, w)
	if !w.IsEncrypted() || !w.IsUnlocked() {
		delete(sum, "wallet_unlocked_until")
	}
	sumB, err := json.Marshal(sum)
	if err != nil {
		return
	}
	f.summaryJSON = sumB
	storeJSONAtomic(&f.summaryAtomic, sumB)
	if len(f.liveJSON) == 0 {
		return
	}
	var live map[string]any
	if json.Unmarshal(f.liveJSON, &live) != nil || live == nil {
		return
	}
	live["summary"] = sum
	liveB, err := json.Marshal(live)
	if err != nil {
		return
	}
	f.liveJSON = liveB
	storeJSONAtomic(&f.liveAtomic, liveB)
}

// RememberAnalytics stores analytics for disk snapshot / dedicated analytics routes.
// It must NOT embed the full payload into /api/live (that froze the dashboard during IBD).
func (f *LiveFeed) RememberAnalytics(detail map[string]any) {
	if f == nil || detail == nil {
		return
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.analyticsJSON = b
	// Strip any previously embedded analytics_summary from the live poll envelope.
	if len(f.liveJSON) > 0 {
		var live map[string]any
		if json.Unmarshal(f.liveJSON, &live) == nil && live["analytics_summary"] != nil {
			delete(live, "analytics_summary")
			if liveB, err := json.Marshal(live); err == nil {
				f.liveJSON = liveB
				storeJSONAtomic(&f.liveAtomic, liveB)
			}
		}
	}
	dir := f.chainDataDir
	sumB := f.summaryJSON
	p2pB := f.p2pJSON
	mpB := f.mempoolJSON
	f.mu.Unlock()
	if dir == "" || len(sumB) == 0 {
		return
	}
	var sum map[string]any
	if json.Unmarshal(sumB, &sum) != nil {
		return
	}
	go f.persistSnapshotAsync(dir, sum, p2pB, mpB, b)
}

func (f *LiveFeed) cachedJSON(atom *atomic.Value, fallback []byte) []byte {
	if atom != nil {
		if v := atom.Load(); v != nil {
			if b, ok := v.([]byte); ok && len(b) > 0 {
				return b
			}
		}
	}
	return fallback
}

func (f *LiveFeed) writeSummary(w http.ResponseWriter, cfg StartConfig) {
	f.mu.RLock()
	b := f.cachedJSON(&f.summaryAtomic, f.summaryJSON)
	f.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if len(b) == 0 {
		_, _ = w.Write([]byte(`{"live":true,"note":"dashboard warming up"}`))
		return
	}
	var snap map[string]any
	if json.Unmarshal(b, &snap) == nil {
		freshenSummaryMap(snap, cfg)
		if nb, err := json.Marshal(snap); err == nil {
			b = nb
		}
	}
	_, _ = w.Write(b)
}

func (f *LiveFeed) writeP2P(w http.ResponseWriter, cfg StartConfig) {
	f.mu.RLock()
	b := f.cachedJSON(&f.p2pAtomic, f.p2pJSON)
	f.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if len(b) == 0 {
		// Request path must stay non-blocking - never call getpeerinfo here.
		_, _ = w.Write([]byte(`{"wired":true,"peer_dialing":true,"live":true,"health":"starting"}`))
		return
	}
	// Bootstrap disk snap must not stick on /api/p2p after IBD is live. Prefer cache,
	// then a bounded RPC peer-count snap (never block on full P2PSnapshot here).
	var p2 map[string]any
	if json.Unmarshal(b, &p2) == nil && p2["from_disk_snapshot"] == true {
		if cached := cachedP2PSnapshot(2 * time.Minute); cached != nil && cached["from_disk_snapshot"] != true {
			if bb, err := json.Marshal(cached); err == nil {
				b = bb
				p2 = cached
			}
		}
		if p2["from_disk_snapshot"] == true {
			if live := peerCountSnapFromRPC(cfg); live != nil {
				live = enrichP2PSnapFromRPC(cfg, live)
				delete(live, "from_disk_snapshot")
				storeP2PSnapshotCache(live)
				if bb, err := json.Marshal(live); err == nil {
					b = bb
					f.publishCachedJSON(nil, bb, nil, nil)
				}
			}
		}
		// Kick a full overlay in the background so the next poll is fresh.
		go f.publishLiveProgress(cfg)
	}
	_, _ = w.Write(b)
}

func (f *LiveFeed) writeMempool(w http.ResponseWriter) {
	f.mu.RLock()
	b := f.mempoolJSON
	f.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if len(b) == 0 {
		_, _ = w.Write([]byte(`{"txs":[],"live":false}`))
		return
	}
	_, _ = w.Write(b)
}

func (f *LiveFeed) writeLive(w http.ResponseWriter, cfg StartConfig) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var b []byte
	if v := f.liveAtomic.Load(); v != nil {
		if raw, ok := v.([]byte); ok && len(raw) > 0 {
			b = raw
		}
	}
	if len(b) == 0 {
		f.mu.RLock()
		b = f.liveJSON
		f.mu.RUnlock()
	}
	if len(b) == 0 {
		_, _ = w.Write([]byte(`{"ok":true,"live":true,"summary":{"dogego_ui_loading":true,"dogego_sync_ok":true},"warming_up":true}`))
		return
	}
	// Hot path: serve precomputed JSON. Only patch when the envelope is missing p2p or
	// still marked as a disk snapshot - never call getpeerinfo / re-marshal analytics here.
	if bytesContainsAny(b, []string{`"p2p":`, `"from_disk_snapshot":true`, `"summary_stale":true`}) {
		if patched := injectLiveP2PFromCache(cfg, b, f); len(patched) > 0 {
			b = patched
		}
		if fixed := sanitizeLiveJSONIfP2PActive(b); len(fixed) > 0 {
			b = fixed
		}
	}
	if fixed := overlayContiguousReconcileOnLiveJSON(b); len(fixed) > 0 {
		b = fixed
	}
	if fresh := overlayLiveCounts(cfg, b); len(fresh) > 0 {
		b = fresh
	}
	_, _ = w.Write(b)
}

// liveHeaderTipFreshSec is how old a header tip may be and still count as
// caught up. Dogecoin blocks are about a minute apart; the node already treats
// 10 minutes as a stale tip.
const liveHeaderTipFreshSec int64 = 600

func headerTipAgeSec(nTime int64) int64 {
	if nTime <= 0 {
		return 0
	}
	now := time.Now().Unix()
	if now <= nTime {
		return 0
	}
	return now - nTime
}

// freshenSummaryMap writes the in-memory tip, chain, and body cursor onto a
// cached summary. It does not read header files or call getpeerinfo.
func freshenSummaryMap(sum map[string]any, cfg StartConfig) {
	if sum == nil {
		return
	}
	prevTip, _ := summaryInt64(sum["tip_height"])
	if j := cfg.ActiveJournal(); j != nil {
		if tip, hash, ok := j.DashboardTip(); ok && tip >= 0 {
			sum["tip_height"] = tip
			sum["header_count"] = tip + 1
			if hash != "" {
				sum["best_hash"] = hash
			}
			if nTime := j.TipTimeUnix(); nTime > 0 {
				sum["dogego_header_tip_time"] = nTime
				sum["dogego_header_tip_age_sec"] = headerTipAgeSec(nTime)
			} else if prevTip == tip {
				if nTime, ok := summaryInt64(sum["dogego_header_tip_time"]); ok && nTime > 0 {
					sum["dogego_header_tip_age_sec"] = headerTipAgeSec(nTime)
				}
			} else {
				delete(sum, "dogego_header_tip_age_sec")
			}
		}
	} else if nTime, ok := summaryInt64(sum["dogego_header_tip_time"]); ok && nTime > 0 {
		sum["dogego_header_tip_age_sec"] = headerTipAgeSec(nTime)
	}
	if cfg.UtxoCache != nil {
		if u := cfg.UtxoCache(); u != nil {
			if h := u.TipHeight(); h >= 0 {
				sum["chain_active_height"] = h
				sum["dogego_utxo_chain_active"] = h
			}
		}
	}
	if cfg.ContiguousRawHeight != nil {
		if h := cfg.ContiguousRawHeight(); h >= 0 {
			sum["contiguous_raw_height"] = h
			sum["dogego_contiguous_raw_height"] = h
		}
	}
	if inN, outN, total, ok := peerSessionCounts(cfg); ok {
		sum["connections_in"] = inN
		sum["connections_out"] = outN
		sum["connections"] = total
	}
	if cfg.Pool != nil {
		sum["mempool_txs"] = cfg.Pool.Count()
		sum["mempool_bytes"] = cfg.Pool.TotalBytes()
		sum["mempool_sequence"] = int64(cfg.Pool.ChangeSequence())
	}
	patchLiveRuntimeFlags(sum, cfg)
	sum["dogego_boot"] = store.BootStatusSnapshot()
	healCaughtUpDashboard(sum)
}

// healCaughtUpDashboard rewrites a cached "Connecting to peers" / downloading
// line once the live heights say the node is at the tip, and says the header
// tip is stale when its nTime is old.
func healCaughtUpDashboard(sum map[string]any) {
	if sum == nil {
		return
	}
	refreshDownloadProgressFields(sum)
	tip, okTip := summaryInt64(sum["tip_height"])
	active, okActive := summaryInt64(sum["chain_active_height"])
	cont, okCont := summaryInt64(sum["contiguous_raw_height"])
	if !okTip || tip < 0 || !okActive || !okCont || active < 0 || cont < 0 {
		return
	}
	behindChain := int64(0)
	if tip > active {
		behindChain = tip - active
	}
	behindBody := int64(0)
	if tip > cont {
		behindBody = tip - cont
	}
	behind := behindChain
	if behindBody > behind {
		behind = behindBody
	}
	sum["blocks_behind_headers"] = behind
	sum["remaining_download_blocks"] = behindBody
	age, okAge := summaryInt64(sum["dogego_header_tip_age_sec"])
	headerStale := okAge && age > liveHeaderTipFreshSec
	if behind <= 2 && !headerStale {
		sum["ibd_active"] = false
		sum["initialblockdownload"] = false
		sum["headers_syncing"] = false
		sum["dogego_header_catch_up_pending"] = false
		sum["sync_phase"] = "block_chain_connected"
		sum["dogego_sync_phase"] = "block_chain_connected"
		sum["sync_status_line"] = "Up to date"
		sum["dogego_sync_status"] = "Up to date"
		sum["dogego_sync_activity"] = map[string]any{
			"headline": "Up to date",
			"detail":   "",
		}
		delete(sum, "from_disk_snapshot")
		delete(sum, "summary_stale")
		return
	}
	if headerStale && behindBody <= 2 {
		line := fmt.Sprintf("Catching up headers (local tip %ds old)", age)
		sum["headers_syncing"] = true
		sum["ibd_active"] = false
		sum["sync_status_line"] = line
		sum["dogego_sync_status"] = line
		sum["dogego_sync_activity"] = map[string]any{
			"headline": "Catching up headers",
			"detail":   line,
		}
		delete(sum, "from_disk_snapshot")
		delete(sum, "summary_stale")
		return
	}
	line, _ := sum["sync_status_line"].(string)
	peers, _ := summaryInt64(sum["connections"])
	if peers > 0 && (line == "Connecting to peers" || strings.Contains(line, "last known")) {
		sum["sync_status_line"] = "Syncing with peers"
		sum["dogego_sync_status"] = "Syncing with peers"
	}
	delete(sum, "from_disk_snapshot")
	delete(sum, "summary_stale")
}

// overlayLiveCounts stamps the real mempool size and session counts onto a
// cached /api/live envelope. The background publisher blocks on the full P2P
// snapshot during connect, and the page then alternates a frozen size (live:
// 2) with the real pool (30 to 50) and paints 0 peers while getdata is flowing.
func overlayLiveCounts(cfg StartConfig, liveB []byte) []byte {
	if len(liveB) == 0 {
		return nil
	}
	var live map[string]any
	if json.Unmarshal(liveB, &live) != nil || live == nil {
		return nil
	}
	sum, _ := live["summary"].(map[string]any)
	if sum == nil {
		sum = map[string]any{}
		live["summary"] = sum
	}
	changed := true
	if cfg.Pool != nil {
		n := cfg.Pool.Count()
		nbytes := cfg.Pool.TotalBytes()
		seq := int64(cfg.Pool.ChangeSequence())
		if cur, ok := summaryInt64(sum["mempool_txs"]); !ok || cur != int64(n) {
			sum["mempool_txs"] = n
			sum["mempool_bytes"] = nbytes
			sum["mempool_sequence"] = seq
			changed = true
		}
		mp, _ := live["mempool"].(map[string]any)
		var cn int64
		var cok bool
		if mp != nil {
			cn, cok = summaryInt64(mp["size"])
		}
		if mp == nil || !cok || cn != int64(n) || mp["dogego_counts_fresh"] != true {
			if mp == nil {
				mp = map[string]any{}
			} else {
				mp = cloneStringAnyMap(mp)
			}
			mp["loaded"] = true
			mp["size"] = n
			mp["bytes"] = nbytes
			mp["mempool_sequence"] = seq
			mp["paused"] = cfg.Pool.Paused()
			mp["dogego_live_overlay"] = true
			mp["dogego_counts_fresh"] = true
			rows, has := transactionRows(mp["transactions"])
			if n == 0 {
				mp["transactions"] = []any{}
				mp["transactions_total"] = 0
				mp["transactions_returned"] = 0
				delete(mp, "dogego_counts_only")
			} else if !has || len(rows) != n {
				delete(mp, "transactions")
				mp["dogego_counts_only"] = true
				mp["transactions_total"] = n
			}
			live["mempool"] = mp
			changed = true
		}
	}
	if _, _, _, ok := peerSessionCounts(cfg); ok {
		p2, _ := live["p2p"].(map[string]any)
		healed := applySessionCountsToSnap(p2, cfg)
		if healed != nil && (p2 == nil || snapLooksColdDialing(p2) || sessionSnapRicher(p2, healed)) {
			overlayP2PProgressOnSummary(sum, healed)
			if h, _ := sum["dogego_sync_status"].(string); strings.EqualFold(h, "Connecting to peers") {
				sum["dogego_sync_status"] = "Syncing with peers"
				sum["sync_status_line"] = "Syncing with peers"
			}
			live["p2p"] = healed
			changed = true
		}
	}
	// Stamp heights and header age after the P2P overlay. That overlay copies
	// the last snapshot's contiguous height and "Connecting to peers" headline,
	// which is how the page stayed frozen while the chain had already moved.
	freshenSummaryMap(sum, cfg)
	if !changed {
		return nil
	}
	out, err := json.Marshal(live)
	if err != nil {
		return nil
	}
	return out
}

func bytesContainsAny(b []byte, needles []string) bool {
	s := string(b)
	// Fast path: if p2p is absent we must inject; if disk/stale flags present we may sanitize.
	if !strings.Contains(s, `"p2p"`) {
		return true
	}
	for _, n := range needles[1:] {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// injectLiveP2PFromCache attaches or refreshes live.p2p from the P2P cache when the envelope
// dropped it (slow summary refresh). Cache-only - no RPC (request path must not block).
func injectLiveP2PFromCache(cfg StartConfig, liveB []byte, f *LiveFeed) []byte {
	var live map[string]any
	if json.Unmarshal(liveB, &live) != nil || live == nil {
		return nil
	}
	f.mu.RLock()
	p2b := f.cachedJSON(&f.p2pAtomic, f.p2pJSON)
	sumB := f.cachedJSON(&f.summaryAtomic, f.summaryJSON)
	f.mu.RUnlock()
	var p2 map[string]any
	if len(p2b) == 0 || json.Unmarshal(p2b, &p2) != nil || p2 == nil {
		return nil
	}
	// Soft heal without RPC (assist/primary rebuild + clear dialing stub text).
	healP2PSnapConnectionCounts(p2)
	_, outSnap, totalSnap := p2pSnapConnectionCounts(p2)
	if outSnap > 0 || totalSnap > 0 {
		p2["peer_dialing"] = false
		delete(p2, "from_disk_snapshot")
		if act, _ := p2["dogego_sync_activity"].(map[string]any); act != nil {
			if h, _ := act["headline"].(string); h == "Connecting to peers" {
				p2["dogego_sync_activity"] = map[string]any{
					"headline": "Syncing blocks",
					"detail":   fmt.Sprintf("%d peer(s) connected - downloading and verifying block bodies.", outSnap),
				}
			}
		}
	}
	need := live["p2p"] == nil
	if !need {
		if cur, ok := live["p2p"].(map[string]any); ok {
			_, outLive, totalLive := p2pSnapConnectionCounts(cur)
			need = totalLive == 0 && outLive == 0 && (totalSnap > 0 || outSnap > 0)
			if !need {
				if act, _ := cur["dogego_sync_activity"].(map[string]any); act != nil {
					if h, _ := act["headline"].(string); h == "Connecting to peers" && outSnap > 0 {
						need = true
					}
				}
			}
		}
	}
	if !need {
		return nil
	}
	live["p2p"] = p2
	delete(live, "analytics_summary") // never re-embed fat analytics on the hot path
	if sum, ok := live["summary"].(map[string]any); ok {
		overlayP2PProgressOnSummary(sum, p2)
		live["summary"] = sum
	} else if len(sumB) > 0 {
		var sum map[string]any
		if json.Unmarshal(sumB, &sum) == nil {
			overlayP2PProgressOnSummary(sum, p2)
			live["summary"] = sum
		}
	}
	if p2PHasLiveProgress(p2) || p2PHasLiveConnections(p2) {
		delete(live, "from_disk_snapshot")
		delete(live, "summary_stale")
	}
	out, err := json.Marshal(live)
	if err != nil {
		return nil
	}
	return out
}

// overlayContiguousReconcileOnLiveJSON injects fresh startup reconcile progress into a
// cached /api/live payload so the dock bar moves between LiveFeed ticks.
func overlayContiguousReconcileOnLiveJSON(b []byte) []byte {
	st, ok := store.ContiguousReconcileProgress()
	if !ok || !st.Active {
		return nil
	}
	var live map[string]any
	if json.Unmarshal(b, &live) != nil || live == nil {
		return nil
	}
	sum, _ := live["summary"].(map[string]any)
	if sum == nil {
		sum = map[string]any{}
		live["summary"] = sum
	}
	if !applyContiguousReconcileLoading(sum) {
		attachContiguousReconcileNote(sum)
		out, err := json.Marshal(live)
		if err != nil {
			return nil
		}
		return out
	}
	live["warming_up"] = true
	out, err := json.Marshal(live)
	if err != nil {
		return nil
	}
	return out
}

// sanitizeLiveJSONIfP2PActive clears from_disk_snapshot / summary_stale when live IBD
// metrics are present so Overview does not freeze on "Showing last known data".
func sanitizeLiveJSONIfP2PActive(b []byte) []byte {
	var live map[string]any
	if json.Unmarshal(b, &live) != nil || live == nil {
		return nil
	}
	p2, _ := live["p2p"].(map[string]any)
	if !p2PHasLiveProgress(p2) {
		return nil
	}
	if p2 != nil && p2["from_disk_snapshot"] == true {
		delete(p2, "from_disk_snapshot")
	}
	sum, _ := live["summary"].(map[string]any)
	need := live["from_disk_snapshot"] == true || live["summary_stale"] == true
	if sum != nil && (sum["from_disk_snapshot"] == true || sum["summary_stale"] == true) {
		need = true
	}
	if sum != nil {
		if line, _ := sum["sync_status_line"].(string); strings.Contains(line, "last known data") {
			need = true
		}
	}
	if !need {
		return nil
	}
	delete(live, "from_disk_snapshot")
	delete(live, "summary_stale")
	if sum != nil {
		clearSummaryStaleFlags(sum)
		overlayP2PProgressOnSummary(sum, p2)
		if line, _ := sum["sync_status_line"].(string); strings.Contains(line, "last known data") {
			if h, _ := sum["dogego_sync_status"].(string); h != "" && !strings.Contains(h, "last known data") {
				sum["sync_status_line"] = h
			} else if act, _ := sum["dogego_sync_activity"].(map[string]any); act != nil {
				if h, _ := act["headline"].(string); h != "" {
					sum["sync_status_line"] = h
					sum["dogego_sync_status"] = h
				}
			}
		}
		live["summary"] = sum
	}
	if p2 != nil {
		live["p2p"] = p2
	}
	out, err := json.Marshal(live)
	if err != nil {
		return nil
	}
	return out
}

func toIntAny(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int32:
		return int(x), true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	default:
		return 0, false
	}
}

// patchLiveChainActive writes the live UTXO tip onto a summary that may have been
// built seconds earlier. A heavy rebuild used to publish the height it saw at
// the start, so the overview sat still while ConnectBlock kept advancing.
func patchLiveChainActive(f *LiveFeed, sum map[string]any, cfg StartConfig) {
	if sum == nil || cfg.SyncSnapshot == nil {
		return
	}
	s := cfg.SyncSnapshot()
	if s.ChainActive >= 0 {
		sum["chain_active_height"] = s.ChainActive
	}
	if s.Wallet >= 0 {
		sum["wallet_index_height"] = s.Wallet
	}
	if s.WalletSpendable >= 0 {
		sum["wallet_spendable_height"] = s.WalletSpendable
	}
	if s.ContiguousRaw >= 0 && s.ChainActive >= 0 {
		lag := s.ContiguousRaw - s.ChainActive
		if lag < 0 {
			lag = 0
		}
		sum["dogego_connect_lag"] = lag
		sum["dogego_stored_bodies_ahead_connect"] = lag
		sum["dogego_utxo_connect_in_flight"] = lag > 64
	}
	if f != nil && s.ChainActive >= 0 {
		f.noteConnectRate(sum, s.ChainActive)
	}
	// Keep overview wallet numbers in step with listunspent without a full summary rebuild.
	if confirmed, immature, utxos, ok := walletBalanceFromUtxoCache(cfg); ok {
		sum["wallet_balance"] = confirmed
		sum["wallet_utxo_count"] = utxos
		if immature > 0 {
			sum["wallet_immature_balance"] = immature
		}
		pending, _ := walletScannedPendingBalance(cfg)
		if credit := walletMempoolReceiveDOGE(cfg); credit > 0 {
			pending += credit
		}
		if pending > 0 {
			sum["wallet_unconfirmed_balance"] = pending
		} else {
			delete(sum, "wallet_unconfirmed_balance")
		}
	}
}

// noteConnectRate fills dogego_connect_blocks_per_minute from chainActive movement.
func (f *LiveFeed) noteConnectRate(sum map[string]any, height int64) {
	if f == nil || sum == nil || height < 0 {
		return
	}
	f.mu.Lock()
	now := time.Now()
	prevH := f.connectRateHeight
	prevAt := f.connectRateAt
	if prevAt.IsZero() || height < prevH {
		f.connectRateHeight = height
		f.connectRateAt = now
		f.mu.Unlock()
		return
	}
	if height == prevH {
		stalled := now.Sub(prevAt) >= 20*time.Second
		f.mu.Unlock()
		if stalled {
			delete(sum, "dogego_connect_blocks_per_minute")
		}
		return
	}
	elapsed := now.Sub(prevAt).Minutes()
	f.connectRateHeight = height
	f.connectRateAt = now
	f.mu.Unlock()
	if elapsed < 0.05 {
		return
	}
	rate := float64(height-prevH) / elapsed
	if rate <= 0 {
		return
	}
	sum["dogego_connect_blocks_per_minute"] = rate
}

// noteContiguousRate fills blk/min from contiguous tip deltas when ibd_progress overlay is missing.
func (f *LiveFeed) noteContiguousRate(sum map[string]any, cont int64) {
	if f == nil || sum == nil || cont < 0 {
		return
	}
	f.mu.Lock()
	now := time.Now()
	prevH := f.contRateHeight
	prevAt := f.contRateAt
	if prevAt.IsZero() || cont < prevH {
		f.contRateHeight = cont
		f.contRateAt = now
		f.mu.Unlock()
		return
	}
	if cont == prevH {
		stalled := now.Sub(prevAt) >= 20*time.Second
		f.mu.Unlock()
		if stalled {
			// Contiguous tip frozen: clear stale rates so dock ETA becomes estimating.
			delete(sum, "contiguous_blocks_per_minute")
			delete(sum, "dogego_contiguous_blocks_per_minute")
			if tip, okTip := summaryInt64(sum["tip_height"]); okTip && tip > cont {
				sum["remaining_download_blocks"] = tip - cont
				sum["sync_eta"] = rpc.FormatSyncETA(tip-cont, 0)
			} else {
				sum["sync_eta"] = rpc.FormatSyncETA(1, 0)
			}
		}
		return
	}
	elapsed := now.Sub(prevAt).Minutes()
	f.contRateHeight = cont
	f.contRateAt = now
	f.mu.Unlock()
	if elapsed < 0.05 {
		return
	}
	rate := float64(cont-prevH) / elapsed
	if rate <= 0 {
		return
	}
	// Live stored-body rate wins over a cached ibd_progress snapshot that can
	// sit unchanged for up to two minutes when P2PSnapshot times out.
	sum["contiguous_blocks_per_minute"] = rate
	sum["dogego_contiguous_blocks_per_minute"] = rate
	if bpm, ok := float64FromAny(sum["blocks_per_minute"]); !ok || bpm <= 0 {
		sum["blocks_per_minute"] = rate
	}
}

// ChainStatsCached returns light chainstats JSON, refreshing at most every minInterval.
func (f *LiveFeed) ChainStatsCached(cfg StartConfig, light bool, minInterval time.Duration) []byte {
	if cfg.ActiveJournal() == nil {
		return nil
	}
	now := time.Now()
	f.mu.RLock()
	if now.Sub(f.chainStatsAt) < minInterval && len(f.chainStatsJSON) > 0 {
		b := f.chainStatsJSON
		f.mu.RUnlock()
		return b
	}
	f.mu.RUnlock()

	chainActive, stored := chainStatsHints(cfg)
	stats := BuildChainStats(cfg.ActiveJournal(), cfg.ActiveRawBlocks(), cfg.PubkeyHashAddrID, now, chainActive, stored, light)
	b, err := json.Marshal(stats)
	if err != nil {
		return nil
	}
	f.mu.Lock()
	f.chainStatsJSON = b
	f.chainStatsAt = now
	f.mu.Unlock()
	return b
}
