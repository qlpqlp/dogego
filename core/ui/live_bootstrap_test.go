// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/rpc"
	"dogego/store"
	"dogego/wallet"
)

func TestMaybeReconcileRawBlockCountRateLimit(t *testing.T) {
	rawCountReconcileAt = time.Time{}
	dir := t.TempDir()
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// No files on disk; contiguous says bodies through 5 - first call reconciles, still estimates.
	got := maybeReconcileRawBlockCount(raw, 5, 0)
	if got != 6 {
		t.Fatalf("first pass got %d want 6", got)
	}
	rawCountReconcileAt = time.Now()
	got2 := maybeReconcileRawBlockCount(raw, 5, 0)
	if got2 != 6 {
		t.Fatalf("rate-limited estimate got %d want 6", got2)
	}
}

func TestBootstrapLiveIfEmpty(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	var f LiveFeed
	cfg := StartConfig{
		Journal:      j,
		ChainDisplay: "mainnet",
		Network:      "mainnet",
		NodeMode:     "full",
	}
	f.bootstrapLiveIfEmpty(cfg)
	f.mu.RLock()
	hasLive := len(f.liveJSON) > 0
	liveJSON := f.liveJSON
	f.mu.RUnlock()
	if !hasLive {
		t.Fatal("expected bootstrap live JSON")
	}
	var live map[string]any
	if err := json.Unmarshal(liveJSON, &live); err != nil {
		t.Fatal(err)
	}
	if live["ok"] != true {
		t.Fatalf("bootstrap live ok=%v", live["ok"])
	}
	sum, _ := live["summary"].(map[string]any)
	if sum == nil || sum["dogego_sync_ok"] != true {
		t.Fatalf("bootstrap summary missing dogego_sync_ok: %#v", sum)
	}
	if sum["dogego_ui_loading"] != true {
		t.Fatalf("expected dogego_ui_loading on warming bootstrap: %#v", sum)
	}
}

func TestWarmingSummaryAttachesWalletEncryption(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	if _, err := w.Encrypt("warming-lock"); err != nil {
		t.Fatal(err)
	}
	sum := warmingSummaryFromManifest(StartConfig{
		Journal:      j,
		Wallet:       w,
		ChainDisplay: "mainnet",
		Network:      "mainnet",
		NodeMode:     "full",
	})
	if sum == nil {
		t.Fatal("expected warming summary")
	}
	if enc, ok := sum["wallet_encrypted"].(bool); !ok || !enc {
		t.Fatalf("warming wallet_encrypted=%#v", sum["wallet_encrypted"])
	}
	if sum["wallet_enabled"] != true {
		t.Fatalf("warming wallet_enabled=%#v", sum["wallet_enabled"])
	}
}

func TestLiveFeedSkipsOverlappingRefresh(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var f LiveFeed
	f.summaryBuild = func(StartConfig) (map[string]any, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		return map[string]any{"ok": true, "tip_height": n}, nil
	}
	done := make(chan struct{})
	go func() {
		f.refresh(StartConfig{})
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first summary build did not start")
	}
	f.refresh(StartConfig{})
	if calls.Load() != 1 {
		t.Fatalf("overlapping refresh started a second BuildSummaryMap: calls=%d", calls.Load())
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("first refresh did not finish")
	}
	if calls.Load() != 1 {
		t.Fatalf("first refresh should be the only build, calls=%d", calls.Load())
	}
}

func TestLiveFeedPublishesP2PWhileSummaryBlocked(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var f LiveFeed
	f.summaryBuild = func(StartConfig) (map[string]any, error) {
		close(started)
		<-release
		return map[string]any{"ok": true, "tip_height": float64(1)}, nil
	}
	cfg := StartConfig{
		P2PSnapshot: func() map[string]any {
			return map[string]any{
				"wired":                   true,
				"contiguous_block_height": 55013,
				"ibd_progress": map[string]any{
					"blocks_per_minute":     12.5,
					"in_flight_batches":     6,
					"lowest_missing_height": 55014,
				},
				"dogego_sync_activity": map[string]any{
					"headline": "Downloading block bodies from height 55014",
				},
			}
		},
	}
	done := make(chan struct{})
	go func() {
		f.refresh(cfg)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("summary build did not start")
	}
	f.refresh(cfg)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.RLock()
		live := append([]byte(nil), f.liveJSON...)
		f.mu.RUnlock()
		if len(live) > 0 {
			var m map[string]any
			if json.Unmarshal(live, &m) == nil {
				p2, _ := m["p2p"].(map[string]any)
				sum, _ := m["summary"].(map[string]any)
				if p2["wired"] == true && m["from_disk_snapshot"] == false && sum["blocks_per_minute"] == 12.5 {
					close(release)
					select {
					case <-done:
					case <-time.After(2 * time.Second):
					}
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(release)
	t.Fatal("expected live P2P overlay while BuildSummaryMap blocked")
}

func TestCommitLiveP2PRecoversFromHungSnapshot(t *testing.T) {
	block := make(chan struct{})
	release := make(chan struct{})
	var f LiveFeed
	f.bootstrapLiveIfEmpty(StartConfig{ChainDataDir: t.TempDir()})
	cfg := StartConfig{
		P2PSnapshot: func() map[string]any {
			select {
			case <-block:
				close(block)
				<-release
				return map[string]any{
					"wired":                true,
					"connections_outbound": 3,
					"ibd_progress":         map[string]any{"blocks_per_minute": 50.0},
				}
			default:
				return map[string]any{
					"wired":                true,
					"connections_outbound": 3,
					"ibd_progress":         map[string]any{"blocks_per_minute": 50.0},
				}
			}
		},
	}
	// Seed stale disk bootstrap p2p.
	f.publishCachedJSON(
		[]byte(`{"tip_height":1,"connections_out":0,"from_disk_snapshot":true}`),
		[]byte(`{"wired":true,"from_disk_snapshot":true,"connections_outbound":0}`),
		nil,
		[]byte(`{"ok":true,"summary":{"tip_height":1},"p2p":{"wired":true,"from_disk_snapshot":true,"connections_outbound":0}}`),
	)
	f.publishLiveProgress(cfg)
	// Second call while first snapshot blocks: must not wedge forever.
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(release)
	}()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.RLock()
		p2b := append([]byte(nil), f.p2pJSON...)
		f.mu.RUnlock()
		if len(p2b) > 0 {
			var p2 map[string]any
			if json.Unmarshal(p2b, &p2) == nil && p2["from_disk_snapshot"] != true && p2["connections_outbound"] == float64(3) {
				return
			}
		}
		f.publishLiveProgress(cfg)
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("expected live p2p overlay to replace disk bootstrap after hung snapshot")
}

func TestPublishCachedJSONAfterRawMessageBootstrap(t *testing.T) {
	dir := t.TempDir()
	sum := map[string]any{"tip_height": float64(1), "network": "mainnet"}
	if err := saveDashboardSnapshot(dir, &dashboardSnapshotFile{
		TipHeight: 1,
		Summary:   sum,
		P2P:       json.RawMessage(`{"wired":true}`),
	}); err != nil {
		t.Fatal(err)
	}
	var f LiveFeed
	f.chainDataDir = dir
	f.bootstrapLiveIfEmpty(StartConfig{ChainDataDir: dir, Network: "mainnet", ChainDisplay: "mainnet"})
	// Disk snapshot P2P is json.RawMessage; live overlay stores plain []byte.
	// atomic.Value panics if those types are mixed.
	f.publishCachedJSON(
		[]byte(`{"ok":true}`),
		[]byte(`{"wired":true,"contiguous_block_height":10}`),
		[]byte(`{"txs":[]}`),
		[]byte(`{"ok":true,"summary":{"ok":true}}`),
	)
}

func TestLiveConnectCatchUpThrottlesHeavySummary(t *testing.T) {
	cfg := StartConfig{SyncSnapshot: func() rpc.SyncSnapshot {
		return rpc.SyncSnapshot{ContiguousRaw: 10_000, ChainActive: 1_000}
	}}
	if !liveIBDActive(cfg) {
		t.Fatal("connect lag must throttle the heavy summary")
	}
	cfg.SyncSnapshot = func() rpc.SyncSnapshot {
		return rpc.SyncSnapshot{ContiguousRaw: 10_000, ChainActive: 9_900}
	}
	if liveIBDActive(cfg) {
		t.Fatal("a small connect lag must not force the IBD summary cadence")
	}
}

func TestPatchLiveChainActiveStampsLiveTip(t *testing.T) {
	f := &LiveFeed{}
	sum := map[string]any{"chain_active_height": int64(10)}
	cfg := StartConfig{SyncSnapshot: func() rpc.SyncSnapshot {
		return rpc.SyncSnapshot{
			Headers: 9_000, ContiguousRaw: 8_000, ChainActive: 5_500,
			Wallet: 100, WalletSpendable: 100,
		}
	}}
	f.patchLiveTipAndContiguous(sum, cfg)
	if got, _ := sum["chain_active_height"].(int64); got != 5_500 {
		t.Fatalf("chain_active_height=%v", sum["chain_active_height"])
	}
	if got, _ := sum["dogego_connect_lag"].(int64); got != 2_500 {
		t.Fatalf("lag=%v", sum["dogego_connect_lag"])
	}
	if sum["dogego_utxo_connect_in_flight"] != true {
		t.Fatal("connect in flight should be set")
	}
}
