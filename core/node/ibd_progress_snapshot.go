// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"dogego/store"
)

// enrichIBDProgressSnapshot adds live block-sync fields for dashboard / P2P ibd_progress.
func enrichIBDProgressSnapshot(snap map[string]interface{}, j *store.HeaderJournal, bs *BlockStoreCtx) {
	enrichIBDProgressSnapshotOpts(snap, j, bs, true)
}

// enrichIBDProgressSnapshotLight skips lowest-missing disk walks so /api/live overlays stay
// under the LiveFeed timeout (full gap scans during IBD were freezing peer/rate metrics).
func enrichIBDProgressSnapshotLight(snap map[string]interface{}, j *store.HeaderJournal, bs *BlockStoreCtx) {
	enrichIBDProgressSnapshotOpts(snap, j, bs, false)
}

func enrichIBDProgressSnapshotOpts(snap map[string]interface{}, j *store.HeaderJournal, bs *BlockStoreCtx, scanGaps bool) {
	if snap == nil {
		return
	}
	if bs != nil {
		cont := bs.ContiguousRawHeight()
		snap["contiguous_raw_height"] = cont
		// Avoid NeedsGenesisBlock (HasStoredBody/locator) on the light/RPC path.
		snap["genesis_missing"] = cont < 0
		snap["bodies_behind_headers"] = BodiesBehindHeaders(bs)
		if bs.DbCacheMB > 0 {
			snap["dbcache_mb"] = bs.DbCacheMB
		}
		if ShouldPauseHeaderCatchUpForBodyIBD(bs, bs.NetworkHeaderHeight()) {
			snap["body_ibd_header_paused"] = true
		}
		if ShouldDeferConnectForBodyDownload(bs) {
			snap["connect_deferred_for_download"] = true
		}
		snap["connect_catch_up_min_lag"] = EffectiveConnectCatchUpMinLag(bs)
		if bs.utxoAheadOfStoredBodies() && bs.Utxo != nil && bs.Utxo.TipHeight() >= 0 {
			snap["snapshot_body_replay"] = true
			snap["snapshot_body_replay_target"] = bs.Utxo.TipHeight()
			if cont >= 0 {
				snap["snapshot_body_replay_remaining"] = bs.Utxo.TipHeight() - cont
			}
		}
		if bs.Utxo != nil {
			if lag := ConnectCatchUpLag(bs, bs.Utxo); lag > 0 {
				snap["connect_lag"] = lag
				snap["connect_catch_up_passes"] = connectCatchUpPasses(lag, bs)
				snap["connect_catch_up_batch"] = connectCatchUpBlocksPerIBDCall(bs)
				snap["connect_catch_up_interval_ms"] = connectCatchUpInterval(lag).Milliseconds()
			}
			if gap := ConnectBodyGapHeight(bs); gap >= 0 {
				snap["connect_body_gap_height"] = gap
			}
			if rate := IBDConnectBlocksPerMinute(); rate > 0 {
				snap["connect_blocks_per_minute"] = rate
			}
		}
	}
	if bs == nil || j == nil || bs.Raw == nil {
		return
	}
	if rate := RecentHeadersPerMinute(); rate > 0 {
		snap["headers_per_minute"] = rate
	}
	var tip int64
	if scanGaps {
		var err error
		tip, _, err = j.SyncTipFromDisk()
		if err != nil || tip < 0 {
			return
		}
	} else {
		var err error
		tip, err = j.TipHeight()
		if err != nil || tip < 0 {
			return
		}
	}
	cont := bs.ContiguousRawHeight()
	if cont >= 0 && tip > cont {
		snap["blocks_behind"] = tip - cont
	}
	bodyIBDEtaMinutes(snap, tip, cont)
	if !scanGaps {
		return
	}
	// Probe one download window above the contiguous frontier. Everything at or below
	// the frontier is covered by definition (Core: BLOCK_HAVE_DATA on the index entry),
	// so the scan never falls back to genesis. The unbounded form ran a 6.4M-height
	// disk walk inside every getwalletinfo once bodies were complete through the tip.
	searchStart := store.LowestMissingSearchStart(j, bs.Raw, cont, bs.chainNet())
	if searchStart > tip {
		return
	}
	searchEnd := searchStart + lowestMissingProbeWindow - 1
	if searchEnd > tip {
		searchEnd = tip
	}
	if low, err := store.LowestMissingBlockHeight(j, bs.Raw, searchStart, searchEnd, bs.chainNet()); err == nil && low >= 0 {
		snap["lowest_missing_height"] = low
		if ahead := rawBlocksAheadOfContiguous(cont, low); ahead > 0 {
			snap["raw_blocks_ahead_of_contiguous"] = ahead
		}
	}
}

// lowestMissingProbeWindow bounds the per-snapshot missing-body probe above the frontier
// (one Core block download window of 1024 plus the stored-ahead pipeline).
const lowestMissingProbeWindow int64 = 2048

func bodyIBDEtaMinutes(snap map[string]interface{}, tip, cont int64) {
	if snap == nil || tip <= cont || cont < 0 {
		return
	}
	shortBPM := float64(0)
	longBPM := float64(0)
	switch v := snap["blocks_per_minute"].(type) {
	case float64:
		shortBPM = v
	case int:
		shortBPM = float64(v)
	case int64:
		shortBPM = float64(v)
	}
	switch v := snap["contiguous_blocks_per_minute"].(type) {
	case float64:
		if v > shortBPM {
			shortBPM = v
		}
	case int:
		if float64(v) > shortBPM {
			shortBPM = float64(v)
		}
	case int64:
		if float64(v) > shortBPM {
			shortBPM = float64(v)
		}
	}
	switch v := snap["blocks_per_minute_lifetime"].(type) {
	case float64:
		longBPM = v
	case int:
		longBPM = float64(v)
	case int64:
		longBPM = float64(v)
	}
	if longBPM <= 0 {
		if v, ok := snap["contiguous_blocks_per_minute_long"].(float64); ok {
			longBPM = v
		}
	}
	bpm := shortBPM
	unreliable := false
	reason := ""
	if emptyStreak, ok := snap["empty_claim_streak"].(int); ok && emptyStreak >= 3 {
		unreliable = true
		reason = "empty_claims"
	}
	if emptyStreak, ok := snap["empty_claim_streak"].(int64); ok && emptyStreak >= 3 {
		unreliable = true
		reason = "empty_claims"
	}
	if holeFree, ok := snap["frontier_hole_inflight"].(bool); ok && !holeFree {
		if ahead, ok2 := snap["raw_blocks_in_flight_ahead"].(int); ok2 && ahead == 0 {
			unreliable = true
			if reason == "" {
				reason = "hole_free_ahead_zero"
			}
		}
		if ahead, ok2 := snap["raw_blocks_in_flight_ahead"].(int64); ok2 && ahead == 0 {
			unreliable = true
			if reason == "" {
				reason = "hole_free_ahead_zero"
			}
		}
	}
	// Prefer longer-window rate when short rate collapsed vs lifetime (stall spike ETA).
	// Do not invent an ETA from lifetime alone while the live window is zero (hole frozen).
	if shortBPM <= 0 {
		return
	}
	if longBPM > 0 && shortBPM*4 < longBPM {
		bpm = longBPM
		unreliable = true
		if reason == "" {
			reason = "short_rate_collapsed"
		}
	}
	eta := int64(float64(tip-cont)/bpm + 0.5)
	snap["body_ibd_eta_minutes"] = eta
	if unreliable {
		snap["body_ibd_eta_unreliable"] = true
		if reason != "" {
			snap["body_ibd_eta_unreliable_reason"] = reason
		}
	}
}

// rawBlocksAheadOfContiguous counts stored-but-non-contiguous heights below lowest_missing.
func rawBlocksAheadOfContiguous(contiguous, lowestMissing int64) int64 {
	if contiguous < 0 || lowestMissing < 0 || lowestMissing <= contiguous+1 {
		return 0
	}
	return lowestMissing - contiguous - 1
}
