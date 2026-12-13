// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"sync"
	"testing"
	"time"

	"dogego/rpc"
	"dogego/store"
)

// Tests in this package add coins between balance calls; disable the
// wallet-row memo for the whole package. TestWalletUtxoRowsCacheSingleFlight
// re-enables it locally.
func init() {
	walletUtxoRowsTTL = 0
}

func withWalletUtxoRowsTTL(t *testing.T, ttl time.Duration) {
	t.Helper()
	prev := walletUtxoRowsTTL
	walletUtxoRowsTTL = ttl
	invalidateWalletUtxoRows()
	t.Cleanup(func() {
		walletUtxoRowsTTL = prev
		invalidateWalletUtxoRows()
	})
}

// Test-only: within the TTL the chainstate is scanned once no matter how many
// dashboard callers ask, and coins added after the snapshot show up once the
// window expires (invalidate forces it here).
func TestWalletUtxoRowsCacheSingleFlight(t *testing.T) {
	withWalletUtxoRowsTTL(t, time.Minute)
	cfg, _, spk := testWalletFastSetup(t)
	addWalletFastUtxo(cfg.UtxoCache(), 1, 1, 2e8, 10, spk)

	var wg sync.WaitGroup
	results := make([]int, 16)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, n, ok := walletBalanceFromUtxoCache(cfg)
			if ok {
				results[i] = n
			} else {
				results[i] = -1
			}
		}(i)
	}
	wg.Wait()
	for i, n := range results {
		if n != 1 {
			t.Fatalf("caller %d saw %d utxos, want 1", i, n)
		}
	}
	// Snapshot is served while fresh: a new coin is not visible yet…
	addWalletFastUtxo(cfg.UtxoCache(), 2, 1, 3e8, 11, spk)
	if _, _, n, _ := walletBalanceFromUtxoCache(cfg); n != 1 {
		t.Fatalf("fresh snapshot should still report 1 utxo, got %d", n)
	}
	// …and visible after invalidation (same as TTL expiry).
	invalidateWalletUtxoRows()
	if _, _, n, _ := walletBalanceFromUtxoCache(cfg); n != 2 {
		t.Fatalf("after invalidate want 2 utxos, got %d", n)
	}
}

// Test-only: a stale snapshot is returned immediately while one background
// scan refreshes it; the caller never waits on the chainstate walk.
func TestWalletUtxoRowsCacheServesStaleThenRefreshes(t *testing.T) {
	withWalletUtxoRowsTTL(t, 30*time.Millisecond)
	cfg, _, spk := testWalletFastSetup(t)
	addWalletFastUtxo(cfg.UtxoCache(), 1, 1, 2e8, 10, spk)
	if _, _, n, _ := walletBalanceFromUtxoCache(cfg); n != 1 {
		t.Fatalf("first scan want 1, got %d", n)
	}
	addWalletFastUtxo(cfg.UtxoCache(), 2, 1, 3e8, 11, spk)
	time.Sleep(40 * time.Millisecond)
	// Stale → served at once (1), background scan kicked.
	if _, _, n, _ := walletBalanceFromUtxoCache(cfg); n != 1 && n != 2 {
		t.Fatalf("stale/refreshed read want 1 or 2, got %d", n)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, _, n, _ := walletBalanceFromUtxoCache(cfg)
		if n == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("background refresh never landed (n=%d)", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCollectWalletUtxoRowsSkipsFullScanWhileConnectLags(t *testing.T) {
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(100)
	cfg := StartConfig{
		UtxoCache: func() *store.UtxoCache { return utxo },
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{ContiguousRaw: 10_000, ChainActive: 100}
		},
	}
	if _, _, _, ok := collectWalletUtxoRowsFromCache(cfg); ok {
		t.Fatal("full chainstate scan must not run while connect lags")
	}
	cfg.SyncSnapshot = func() rpc.SyncSnapshot {
		return rpc.SyncSnapshot{ContiguousRaw: 200, ChainActive: 100}
	}
	// Lag 100 is under the cutoff. No wallet scripts, so the scan reports not ok
	// for a different reason and must get past the lag gate.
	if utxoConnectLagForWallet(cfg) > 512 {
		t.Fatal("small lag must not trip the scan gate")
	}
}
