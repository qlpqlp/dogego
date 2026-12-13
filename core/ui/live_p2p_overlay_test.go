// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"testing"
)

func TestOverlayP2PConnectionCountsUpdatesSummaryWithoutIBDProgress(t *testing.T) {
	sum := map[string]any{
		"connections_out": 0,
		"connections_in":  0,
		"tip_height":      int64(100),
	}
	p2p := map[string]any{
		"connections_outbound": 12,
		"connections_inbound":  3,
		"p2p_connectivity":     "both",
		"health":               "ok",
		"health_message":       "Multi-peer sync active",
		// Intentionally no ibd_progress - overlay must still refresh peer counts.
	}
	overlayP2PProgressOnSummary(sum, p2p)
	if sum["connections_out"] != 12 || sum["connections_in"] != 3 {
		t.Fatalf("connections out=%v in=%v", sum["connections_out"], sum["connections_in"])
	}
	if sum["p2p_connectivity"] != "both" || sum["p2p_health"] != "ok" {
		t.Fatalf("p2p fields: %#v", sum)
	}
	if sum["relay_note"] != "Multi-peer sync active" {
		t.Fatalf("relay_note=%v", sum["relay_note"])
	}
}

func TestOverlayP2PProgressCopiesHeaderAndBodyRates(t *testing.T) {
	sum := map[string]any{"tip_height": int64(100), "chain_active_height": int64(10), "contiguous_raw_height": int64(50)}
	p2p := map[string]any{
		"ibd_progress": map[string]any{
			"blocks_per_minute":            1234.5,
			"contiguous_blocks_per_minute": 800.0,
			"headers_per_minute":           20000.0,
		},
	}
	overlayP2PProgressOnSummary(sum, p2p)
	if sum["blocks_per_minute"] != 1234.5 {
		t.Fatalf("blocks_per_minute=%v", sum["blocks_per_minute"])
	}
	if sum["headers_per_minute"] != 20000.0 {
		t.Fatalf("headers_per_minute=%v", sum["headers_per_minute"])
	}
	if sum["contiguous_blocks_per_minute"] != 800.0 {
		t.Fatalf("contiguous=%v", sum["contiguous_blocks_per_minute"])
	}
}

func TestOverlayP2PProgressClearsDiskSnapshotFlags(t *testing.T) {
	sum := map[string]any{
		"from_disk_snapshot": true,
		"summary_stale":      true,
		"tip_height":         int64(100),
	}
	p2p := map[string]any{
		"contiguous_block_height": 55013,
		"ibd_progress": map[string]any{
			"blocks_per_minute": 12.5,
		},
	}
	overlayP2PProgressOnSummary(sum, p2p)
	if sum["from_disk_snapshot"] != nil || sum["summary_stale"] != nil {
		t.Fatalf("live overlay must clear stale flags: %#v", sum)
	}
	if sum["blocks_per_minute"] != 12.5 {
		t.Fatalf("blocks_per_minute=%v", sum["blocks_per_minute"])
	}
}

func TestSanitizeLiveJSONIfP2PActiveClearsDiskSnapshot(t *testing.T) {
	in, _ := json.Marshal(map[string]any{
		"ok":                 true,
		"from_disk_snapshot": true,
		"summary_stale":      true,
		"summary": map[string]any{
			"from_disk_snapshot": true,
			"summary_stale":      true,
			"tip_height":         float64(100),
			"sync_status_line":   "Showing last known data · refreshing…",
		},
		"p2p": map[string]any{
			"wired":                   true,
			"contiguous_block_height": 55000,
			"ibd_progress": map[string]any{
				"blocks_per_minute": 200.0,
			},
			"dogego_sync_activity": map[string]any{
				"headline": "Downloading block bodies",
			},
		},
	})
	out := sanitizeLiveJSONIfP2PActive(in)
	if len(out) == 0 {
		t.Fatal("expected sanitized live JSON")
	}
	var live map[string]any
	if err := json.Unmarshal(out, &live); err != nil {
		t.Fatal(err)
	}
	if live["from_disk_snapshot"] != nil || live["summary_stale"] != nil {
		t.Fatalf("envelope still stale: %#v", live)
	}
	sum, _ := live["summary"].(map[string]any)
	if sum["from_disk_snapshot"] != nil || sum["summary_stale"] != nil {
		t.Fatalf("summary still stale: %#v", sum)
	}
	if sum["blocks_per_minute"] != 200.0 {
		t.Fatalf("blocks_per_minute=%v", sum["blocks_per_minute"])
	}
}

func TestP2PHasLiveProgressIgnoresZeroedDiskSnapshot(t *testing.T) {
	p2p := map[string]any{
		"from_disk_snapshot":       true,
		"contiguous_block_height":  674269,
		"connections_outbound":     0,
		"block_assist_connections": 17,
		"health_message":           "P2P active with 18 outbound sync connection(s).",
	}
	if p2PHasLiveProgress(p2p) {
		t.Fatal("zeroed disk snapshot must not count as live progress")
	}
	delete(p2p, "from_disk_snapshot")
	if !p2PHasLiveProgress(p2p) {
		t.Fatal("assist connections without from_disk should count as live")
	}
}

func TestOverlayDoesNotDoubleCountAssistOnFullSnap(t *testing.T) {
	sum := map[string]any{"connections_out": 0}
	p2p := map[string]any{
		"connections_outbound":          18,
		"connections_inbound":           0,
		"block_assist_connections":      17,
		"dedicated_header_connections":  0,
		"sync_outbound_includes_assist": true,
		"primary_peer":                  "1.2.3.4:22556",
	}
	overlayP2PConnectionCounts(sum, p2p)
	if sum["connections_out"] != 18 {
		t.Fatalf("full snap already includes assist: out=%v want 18", sum["connections_out"])
	}
}

func TestRefreshDownloadProgressSetsETAWithoutChainActive(t *testing.T) {
	sum := map[string]any{
		"tip_height":                   int64(1000),
		"contiguous_raw_height":        int64(400),
		"contiguous_blocks_per_minute": 10.0,
	}
	refreshDownloadProgressFields(sum)
	if got := sum["remaining_download_blocks"]; got != int64(600) {
		t.Fatalf("remaining=%v want 600", got)
	}
	eta, _ := sum["sync_eta"].(string)
	if eta == "" {
		t.Fatal("sync_eta must be set from tip-contiguous even without chain_active_height")
	}
}

func TestOverlayRebuildsOutboundFromAssistWhenZeroed(t *testing.T) {
	sum := map[string]any{"connections_out": 0}
	p2p := map[string]any{
		"connections_outbound":         0,
		"block_assist_connections":     17,
		"dedicated_header_connections": 0,
		"primary_peer":                 "1.2.3.4:22556",
	}
	overlayP2PConnectionCounts(sum, p2p)
	if sum["connections_out"] != 18 {
		t.Fatalf("rebuilt out=%v want 18", sum["connections_out"])
	}
}

func TestOverlayKeepsPeersZeroOnDiskSnapshot(t *testing.T) {
	sum := map[string]any{
		"connections_out":    0,
		"from_disk_snapshot": true,
		"blocks_per_minute":  999.0,
		"summary_stale":      true,
	}
	p2p := map[string]any{
		"from_disk_snapshot":       true,
		"connections_outbound":     0,
		"block_assist_connections": 17,
		"primary_peer":             "1.2.3.4:22556",
		"ibd_progress": map[string]any{
			"blocks_per_minute": 250.0,
		},
		"health_message": "P2P active with 18 outbound sync connection(s).",
	}
	overlayP2PProgressOnSummary(sum, p2p)
	if sum["connections_out"] != 0 {
		t.Fatalf("disk bootstrap must keep peers at 0, got %v", sum["connections_out"])
	}
	if sum["blocks_per_minute"] != 999.0 {
		// Early return must not overwrite with stale disk ibd_progress either.
		t.Fatalf("disk overlay must not apply rates; blocks_per_minute=%v", sum["blocks_per_minute"])
	}
	if sum["from_disk_snapshot"] != true || sum["summary_stale"] != true {
		t.Fatalf("disk bootstrap must keep stale flags: %#v", sum)
	}
}

func TestEnrichP2PSnapFromRPCMergesGetPeerInfoCounts(t *testing.T) {
	cfg := StartConfig{
		RPCInvoke: func(method string, params []json.RawMessage) map[string]interface{} {
			if method != "getpeerinfo" {
				return nil
			}
			return map[string]interface{}{
				"jsonrpc": "1.0",
				"id":      1,
				"result": []interface{}{
					map[string]interface{}{"addr": "1.2.3.4:22556", "inbound": false},
					map[string]interface{}{"addr": "5.6.7.8:22556", "inbound": false},
					map[string]interface{}{"addr": "9.9.9.9:22556", "inbound": true},
				},
			}
		},
	}
	snap := map[string]any{
		"wired":                true,
		"peer_dialing":         true,
		"connections_outbound": 0,
		"ibd_progress":         map[string]any{"blocks_per_minute": 42.0},
		"dogego_sync_activity": map[string]any{
			"headline": "Connecting to peers",
			"detail":   "Dialing…",
		},
	}
	enriched := enrichP2PSnapFromRPC(cfg, snap)
	if enriched["connections_outbound"] != 2 {
		t.Fatalf("outbound=%v want 2", enriched["connections_outbound"])
	}
	if enriched["connections_inbound"] != 1 {
		t.Fatalf("inbound=%v want 1", enriched["connections_inbound"])
	}
	if enriched["peer_dialing"] != false {
		t.Fatalf("peer_dialing=%v", enriched["peer_dialing"])
	}
	if prog, _ := enriched["ibd_progress"].(map[string]any); prog["blocks_per_minute"] != 42.0 {
		t.Fatalf("ibd_progress must be preserved: %#v", enriched["ibd_progress"])
	}
	act, _ := enriched["dogego_sync_activity"].(map[string]any)
	if act == nil || act["headline"] == "Connecting to peers" {
		t.Fatalf("stale connecting activity must be replaced: %#v", act)
	}
}

func TestEnrichClearsConnectingWhenPeersAlreadyPresent(t *testing.T) {
	cfg := StartConfig{}
	snap := map[string]any{
		"wired":                true,
		"connections_outbound": 12,
		"peer_dialing":         false,
		"dogego_sync_activity": map[string]any{"headline": "Connecting to peers"},
		"ibd_progress":         map[string]any{"blocks_per_minute": 100.0},
	}
	enriched := enrichP2PSnapFromRPC(cfg, snap)
	act, _ := enriched["dogego_sync_activity"].(map[string]any)
	if act == nil || act["headline"] == "Connecting to peers" {
		t.Fatalf("want syncing headline, got %#v", act)
	}
	if enriched["ibd_progress"] == nil {
		t.Fatal("ibd_progress dropped")
	}
}

func TestEnrichOverlaysInboundWhenSnapHasOutboundOnly(t *testing.T) {
	// enrichP2PSnapFromRPC only calls getpeerinfo when the snap looks empty
	// (avoids stalling /api/live under IBD). A non-empty outbound snap is left as-is.
	cfg := StartConfig{
		RPCInvoke: func(method string, params []json.RawMessage) map[string]interface{} {
			t.Fatalf("unexpected RPC %s when snap already has outbound peers", method)
			return nil
		},
	}
	snap := map[string]any{
		"wired":                true,
		"connections_outbound": 12,
		"connections_inbound":  0,
		"connections_total":    12,
	}
	enriched := enrichP2PSnapFromRPC(cfg, snap)
	if enriched["connections_outbound"] != 12 {
		t.Fatalf("outbound=%v want 12", enriched["connections_outbound"])
	}
	if enriched["connections_inbound"] != 0 {
		t.Fatalf("inbound=%v want 0 (RPC overlay skipped for non-empty snap)", enriched["connections_inbound"])
	}
}

func TestSanitizeLeavesDiskBootstrapAlone(t *testing.T) {
	in, _ := json.Marshal(map[string]any{
		"ok":                 true,
		"from_disk_snapshot": true,
		"summary_stale":      true,
		"summary": map[string]any{
			"from_disk_snapshot": true,
			"connections_out":    0,
		},
		"p2p": map[string]any{
			"from_disk_snapshot":       true,
			"block_assist_connections": 17,
			"health_message":           "P2P active with 18 outbound sync connection(s).",
		},
	})
	if out := sanitizeLiveJSONIfP2PActive(in); len(out) != 0 {
		t.Fatalf("disk bootstrap must not be promoted to live: %s", out)
	}
}

func TestSanitizePromotesPeerDialingDiskBootstrap(t *testing.T) {
	in, _ := json.Marshal(map[string]any{
		"ok":                 true,
		"from_disk_snapshot": true,
		"summary_stale":      true,
		"summary": map[string]any{
			"from_disk_snapshot": true,
			"sync_status_line":   "Showing last known data",
		},
		"p2p": map[string]any{
			"from_disk_snapshot": true,
			"peer_dialing":       true,
			"dogego_sync_activity": map[string]any{
				"headline": "Connecting to peers",
			},
		},
	})
	out := sanitizeLiveJSONIfP2PActive(in)
	if len(out) == 0 {
		t.Fatal("peer_dialing disk bootstrap should promote sync activity")
	}
	var live map[string]any
	if err := json.Unmarshal(out, &live); err != nil {
		t.Fatal(err)
	}
	if live["from_disk_snapshot"] != nil || live["summary_stale"] != nil {
		t.Fatalf("envelope stale flags should clear: %#v", live)
	}
	sum, _ := live["summary"].(map[string]any)
	if sum["sync_status_line"] != "Connecting to peers" {
		t.Fatalf("sync_status_line=%v", sum["sync_status_line"])
	}
}

func TestRefreshDownloadProgressUpdatesRemainingFromContiguous(t *testing.T) {
	sum := map[string]any{
		"tip_height":                   int64(1000),
		"chain_active_height":          int64(100),
		"contiguous_raw_height":        int64(400),
		"remaining_download_blocks":    int64(900),
		"peer_start_height":            int64(1000),
		"dogego_tx_index_through":      int64(200),
		"contiguous_blocks_per_minute": 10.0,
	}
	refreshDownloadProgressFields(sum)
	if got := sum["remaining_download_blocks"]; got != int64(600) {
		t.Fatalf("remaining=%v want 600", got)
	}
	blocksPct, ok := sum["blocks_sync_pct"].(float64)
	if !ok || blocksPct < 40 || blocksPct > 41 {
		t.Fatalf("blocks_sync_pct=%v", sum["blocks_sync_pct"])
	}
	idxPct, ok := sum["index_sync_pct"].(float64)
	if !ok || idxPct < 20 || idxPct > 21 {
		t.Fatalf("index_sync_pct=%v", sum["index_sync_pct"])
	}
}

func TestOverlayWithoutIBDProgressStillRefreshesRemaining(t *testing.T) {
	sum := map[string]any{
		"tip_height":                int64(500),
		"contiguous_raw_height":     int64(100),
		"remaining_download_blocks": int64(499),
		"chain_active_height":       int64(50),
	}
	overlayP2PProgressOnSummary(sum, map[string]any{
		"connections_outbound":    8,
		"connections_inbound":     0,
		"contiguous_block_height": int64(250),
	})
	if sum["contiguous_raw_height"] != int64(250) {
		t.Fatalf("contiguous=%v want 250", sum["contiguous_raw_height"])
	}
	if got := sum["remaining_download_blocks"]; got != int64(250) {
		t.Fatalf("remaining=%v want 250", got)
	}
}

func TestOverlayFollowsLiveContiguousHoleDown(t *testing.T) {
	sum := map[string]any{
		"tip_height":            int64(6_395_445),
		"contiguous_raw_height": int64(6_260_964),
	}
	overlayP2PProgressOnSummary(sum, map[string]any{
		"connections_outbound": 40,
		"ibd_progress": map[string]any{
			"contiguous_raw_height": int64(3_574_073),
		},
	})
	if sum["contiguous_raw_height"] != int64(3_574_073) {
		t.Fatalf("contiguous=%v want live hole 3574073", sum["contiguous_raw_height"])
	}
}

func TestOverlayMissingContiguousDoesNotZeroStoredHeight(t *testing.T) {
	sum := map[string]any{
		"tip_height":            int64(500),
		"contiguous_raw_height": int64(250),
		"chain_active_height":   int64(50),
	}
	overlayP2PProgressOnSummary(sum, map[string]any{
		"connections_outbound": 2,
		"connections_inbound":  0,
	})
	if sum["contiguous_raw_height"] != int64(250) {
		t.Fatalf("contiguous clobbered to %v", sum["contiguous_raw_height"])
	}
}

func TestOverlayRefreshesPeerStartHeight(t *testing.T) {
	sum := map[string]any{
		"tip_height":            int64(6_381_300),
		"peer_start_height":     int64(6_380_987),
		"contiguous_raw_height": int64(6_381_300),
	}
	overlayP2PProgressOnSummary(sum, map[string]any{
		"connections_outbound": 12,
		"connections_inbound":  0,
		"connections_total":    12,
		"peer_start_height":    int64(6_381_345),
	})
	got, _ := summaryInt64(sum["peer_start_height"])
	if got != 6_381_345 {
		t.Fatalf("peer_start_height=%d want 6381345 (live P2P must unstick frozen summary)", got)
	}
}

func TestApplySessionCountsReplacesColdDialing(t *testing.T) {
	cfg := StartConfig{
		PeerSessionCounts: func() (int, int, int) { return 2, 6, 8 },
	}
	got := applySessionCountsToSnap(minimalDialingP2PSnap(), cfg)
	if got["peer_dialing"] != false {
		t.Fatalf("peer_dialing=%v", got["peer_dialing"])
	}
	if got["connections_inbound"] != 2 || got["connections_outbound"] != 6 || got["connections_total"] != 8 {
		t.Fatalf("counts=%v %v %v", got["connections_inbound"], got["connections_outbound"], got["connections_total"])
	}
	sum := map[string]any{"connections_in": 0, "connections_out": 0, "connections": 0}
	overlayP2PProgressOnSummary(sum, got)
	if sum["connections_in"] != 2 || sum["connections_out"] != 6 || sum["connections"] != 8 {
		t.Fatalf("summary counts=%v %v %v", sum["connections_in"], sum["connections_out"], sum["connections"])
	}
}

func TestApplySessionCountsLeavesLiveSnap(t *testing.T) {
	cfg := StartConfig{
		PeerSessionCounts: func() (int, int, int) { return 1, 1, 2 },
	}
	snap := map[string]any{
		"peer_dialing":         false,
		"connections_outbound": 4,
		"connections_inbound":  1,
		"connections_total":    5,
	}
	got := applySessionCountsToSnap(snap, cfg)
	if got["connections_outbound"] != 4 || got["connections_total"] != 5 {
		t.Fatalf("live snap changed: %#v", got)
	}
}

type mempoolCountStub struct {
	n      int
	bytes  int
	seq    uint64
	paused bool
}

func (p mempoolCountStub) Count() int             { return p.n }
func (p mempoolCountStub) TotalBytes() int        { return p.bytes }
func (p mempoolCountStub) ChangeSequence() uint64 { return p.seq }
func (p mempoolCountStub) Paused() bool           { return p.paused }

func TestRefreshLiveMempoolCountsDoesNotPublishEmptyOverLivePool(t *testing.T) {
	sum := map[string]any{"mempool_txs": 0, "mempool_bytes": 0}
	mp, b := refreshLiveMempoolCounts(mempoolCountStub{n: 14, bytes: 22000, seq: 250}, map[string]any{
		"size": 0, "transactions": []any{}, "dogego_live_overlay": true,
	}, sum)
	if b == nil {
		t.Fatal("expected updated mempool json")
	}
	if sum["mempool_txs"] != 14 || sum["mempool_bytes"] != 22000 {
		t.Fatalf("summary txs=%v bytes=%v", sum["mempool_txs"], sum["mempool_bytes"])
	}
	if mp["dogego_counts_only"] != true {
		t.Fatalf("counts_only=%v", mp["dogego_counts_only"])
	}
	if _, ok := mp["transactions"]; ok {
		t.Fatal("stale empty rows must not be republished over a non-empty pool")
	}
	if _, b2 := refreshLiveMempoolCounts(mempoolCountStub{n: 14, bytes: 22000, seq: 250}, mp, sum); b2 != nil {
		t.Fatal("unchanged counts must not republish")
	}
	rows := []any{map[string]any{"txid": "aa", "vsize": 200}, map[string]any{"txid": "bb", "vsize": 300}}
	kept, _ := refreshLiveMempoolCounts(mempoolCountStub{n: 2, bytes: 500, seq: 3}, map[string]any{
		"transactions": rows, "dogego_counts_fresh": true,
	}, sum)
	if _, ok := kept["transactions"]; !ok {
		t.Fatal("matching row list should stay")
	}
	empty, _ := refreshLiveMempoolCounts(mempoolCountStub{n: 0, bytes: 0, seq: 4}, kept, sum)
	gotRows, _ := empty["transactions"].([]any)
	if len(gotRows) != 0 || empty["dogego_counts_only"] == true {
		t.Fatalf("empty pool rows=%v counts_only=%v", gotRows, empty["dogego_counts_only"])
	}
}
