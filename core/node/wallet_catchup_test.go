// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dogego/chain"
	"dogego/rpc"
	"dogego/store"
	"dogego/wallet"
)

func TestWalletChainstateSeedNeeded(t *testing.T) {
	if walletChainstateSeedNeeded(true, 100, 100) {
		t.Fatal("owned index already merged with chainstate")
	}
	if !walletChainstateSeedNeeded(false, 6_447_965, 6_447_965) {
		t.Fatal("a wallet saved before the owned index needs one walk even with its cursor at tip")
	}
	if !walletChainstateSeedNeeded(false, 6_447_960, 6_447_965) {
		t.Fatal("cursor a few blocks past chainActive is covered by the connect hook")
	}
	if walletChainstateSeedNeeded(false, 1_670_000, 6_448_000) {
		t.Fatal("chainstate rebuild far below the history cursor: the walk would miss coins in between")
	}
	if walletChainstateSeedNeeded(false, -1, -1) {
		t.Fatal("no chainstate tip")
	}
}

func testWalletCatchUpSetup(t *testing.T) (context.Context, *rpc.DataPaths, *store.HeaderJournal, *store.RawBlockStore, *wallet.Disk, int64) {
	t.Helper()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	chainDir := t.TempDir()
	j, raw := putBundledTestChain(t, chainDir, 4)
	cont, err := store.ContiguousRawBodyHeight(j, raw)
	if err != nil || cont < 0 {
		t.Fatalf("contiguous=%d err=%v", cont, err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(chainDir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(cont)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	paths := &rpc.DataPaths{
		Utxo:                utxo,
		ContiguousRawHeight: func() int64 { return cont },
	}
	return ctx, paths, j, raw, w, cont
}

func TestWalletCatchUpRescanSkipsWhenIndexedThroughTip(t *testing.T) {
	ctx, paths, j, raw, w, cont := testWalletCatchUpSetup(t)
	w.SeedScannedTx([]wallet.ScannedTx{{
		TxID: "aa", Category: "receive", BlockHeight: cont,
	}})
	var called atomic.Bool
	paths.SyncUtxo = func() error {
		called.Store(true)
		return nil
	}
	paths.WalletRescanBlocksThrough = func(start, end int64) error {
		t.Fatalf("rescan %d..%d should be skipped when indexed through %d", start, end, cont)
		return nil
	}
	StartWalletCatchUpRescan(ctx, paths, j, raw, w)
	time.Sleep(250 * time.Millisecond)
	if called.Load() {
		t.Fatal("SyncUtxo should be skipped when UTXO tip covers contiguous bodies")
	}
}

func TestWalletCatchUpRescanIncrementalFromCursor(t *testing.T) {
	ctx, paths, j, raw, w, cont := testWalletCatchUpSetup(t)
	done := make(chan [2]int64, 1)
	paths.WalletRescanBlocksThrough = func(start, end int64) error {
		done <- [2]int64{start, end}
		return nil
	}
	StartWalletCatchUpRescan(ctx, paths, j, raw, w)
	var rangeH [2]int64
	select {
	case rangeH = <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for catch-up rescan (contiguous=%d max=%d)", cont, w.MaxScannedBlockHeight())
	}
	if rangeH[0] != 0 {
		t.Fatalf("rescan start=%d want 0 (fresh wallet, contiguous %d)", rangeH[0], cont)
	}
	if rangeH[1] != cont {
		t.Fatalf("rescan end=%d want contiguous %d", rangeH[1], cont)
	}
}

func TestShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(t *testing.T) {
	if !ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(-1, 10) {
		t.Fatal("unknown header tip must defer wallet scan")
	}
	if !ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(10, -1) {
		t.Fatal("unknown contiguous bodies must defer wallet scan")
	}
	if !ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(10_000, 100) {
		t.Fatal("headers far ahead of bodies must defer wallet scan")
	}
	if ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(10_000, 10_000) {
		t.Fatal("bodies at header tip must allow wallet scan")
	}
	if ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(10_000, 9_600) {
		t.Fatal("a few hundred blocks behind the header tip must still scan stored history")
	}
	if !ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(10_000, 10_000-walletCatchUpScanGap-1) {
		t.Fatal("body IBD beyond the scan window must defer wallet history")
	}
}

func TestWalletCatchUpDoesNotWaitForConnectLag(t *testing.T) {
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(5_000_000)
	paths := &rpc.DataPaths{Utxo: utxo}
	msg := walletCatchUpDeferReason(paths, nil, 5_010_000)
	if strings.Contains(msg, "chainActive") {
		t.Fatalf("history scan must not wait on UTXO connect: %q", msg)
	}
	_, paths2, j, _, _, cont := testWalletCatchUpSetup(t)
	paths2.Utxo.SetTipHeightForTest(0)
	msg = walletCatchUpDeferReason(paths2, j, cont)
	if msg != "" {
		t.Fatalf("bodies at the header tip must scan while chainActive lags, got %q", msg)
	}
}

func TestWalletCatchUpDeferReasonBodiesLagNotLiveTip(t *testing.T) {
	msg := walletCatchUpDeferReason(nil, nil, 6_383_936)
	if msg == "" {
		t.Fatal("unknown journal must defer")
	}
	_, paths, j, _, _, cont := testWalletCatchUpSetup(t)
	prev, err := j.ReadHeaderAt(cont)
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, prev, int(walletCatchUpScanGap)+100)
	msg = walletCatchUpDeferReason(paths, j, cont)
	if msg == "" || !strings.Contains(msg, "bodies at header tip") {
		t.Fatalf("body lag must name bodies, got %q", msg)
	}
	if strings.Contains(msg, "live header tip") {
		t.Fatalf("must not blame live headers when the gate is body lag: %q", msg)
	}
}

func TestShouldDeferWalletCatchUpWhenHeaderCatchUpPending(t *testing.T) {
	_, paths, j, _, _, _ := testWalletCatchUpSetup(t)
	tip := walletCatchUpHeaderTip(j)
	if tip < 0 {
		t.Fatal("expected header tip")
	}
	if shouldDeferWalletCatchUpForLiveTip(paths, j, tip) {
		t.Fatal("bodies at header tip with no catch-up pending must allow wallet scan")
	}
	paths.HeaderCatchUpPending = func() bool { return true }
	if shouldDeferWalletCatchUpForLiveTip(paths, j, tip) {
		t.Fatal("header catch-up pending must not block a local history scan")
	}
	paths.AdvertisedPeerHeight = func() int32 { return int32(tip) }
	if shouldDeferWalletCatchUpForLiveTip(paths, j, tip) {
		t.Fatal("dedicated tip-follow at matching peer height must not block wallet history")
	}
	paths.AdvertisedPeerHeight = func() int32 { return int32(tip + 1) }
	if shouldDeferWalletCatchUpForLiveTip(paths, j, tip) {
		t.Fatal("handshake snapshot +1 must not block wallet history")
	}
	paths.AdvertisedPeerHeight = func() int32 { return int32(tip + 26) }
	if shouldDeferWalletCatchUpForLiveTip(paths, j, tip) {
		t.Fatal("local bodies at the header tip must scan even when peers advertise a lead")
	}
}

func TestWalletCatchUpRescanRunsOverStoredBodiesWhenHeadersLead(t *testing.T) {
	ctx, paths, j, raw, w, cont := testWalletCatchUpSetup(t)
	prev, err := j.ReadHeaderAt(cont)
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, prev, int(walletCatchUpScanGap)+100)
	done := make(chan [2]int64, 1)
	paths.WalletRescanBlocksThrough = func(start, end int64) error {
		done <- [2]int64{start, end}
		return nil
	}
	StartWalletCatchUpRescan(ctx, paths, j, raw, w)
	select {
	case rangeH := <-done:
		t.Fatalf("wallet scan %d..%d must wait until bodies catch headers (contiguous %d)", rangeH[0], rangeH[1], cont)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestWalletCatchUpRescanContinuesAfterPartialIndex(t *testing.T) {
	ctx, paths, j, raw, w, cont := testWalletCatchUpSetup(t)
	if cont < 1 {
		t.Skipf("contiguous=%d; need at least height 1 for partial cursor", cont)
	}
	w.SeedScannedTx([]wallet.ScannedTx{{
		TxID: "bb", Category: "receive", BlockHeight: 0,
	}})
	done := make(chan int64, 1)
	paths.WalletRescanBlocksThrough = func(start, end int64) error {
		done <- start
		return nil
	}
	StartWalletCatchUpRescan(ctx, paths, j, raw, w)
	select {
	case start := <-done:
		if start != 1 {
			t.Fatalf("rescan start=%d want 1 (indexed through 0, contiguous %d)", start, cont)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for partial catch-up rescan")
	}
}

func TestShouldDeferSecondaryIndexUntilWallet(t *testing.T) {
	if ShouldDeferSecondaryIndexUntilWallet(nil, 10) {
		t.Fatal("nil walletThrough must not block indexes")
	}
	if !ShouldDeferSecondaryIndexUntilWallet(func() int64 { return -1 }, 10) {
		t.Fatal("unscanned wallet must block indexes")
	}
	if !ShouldDeferSecondaryIndexUntilWallet(func() int64 { return 3 }, 10) {
		t.Fatal("wallet behind contiguous must block indexes")
	}
	if ShouldDeferSecondaryIndexUntilWallet(func() int64 { return 10 }, 10) {
		t.Fatal("wallet through contiguous must not block indexes")
	}
	if ShouldDeferSecondaryIndexUntilWallet(func() int64 { return 3 }, -1) {
		t.Fatal("unknown contiguous must not block indexes")
	}
}

func TestWalletCatchUpRescanFollowsChainActivePastContiguous(t *testing.T) {
	ctx, paths, j, raw, w, cont := testWalletCatchUpSetup(t)
	w.SeedScannedTx([]wallet.ScannedTx{{
		TxID: "cc", Category: "receive", BlockHeight: cont,
	}})
	paths.ContiguousRawHeight = func() int64 { return cont }
	paths.Utxo.SetTipHeightForTest(cont + 10)
	done := make(chan [2]int64, 1)
	paths.WalletRescanBlocksThrough = func(start, end int64) error {
		done <- [2]int64{start, end}
		return nil
	}
	StartWalletCatchUpRescan(ctx, paths, j, raw, w)
	select {
	case rangeH := <-done:
		if rangeH[0] != cont+1 {
			t.Fatalf("start=%d want %d (cursor at contiguous %d)", rangeH[0], cont+1, cont)
		}
		if rangeH[1] != cont+10 {
			t.Fatalf("end=%d want chainActive %d", rangeH[1], cont+10)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out: catch-up must scan the window UTXO cache loaded past contiguous")
	}
}

func TestWalletCatchUpRescanRunsDespiteConnectLag(t *testing.T) {
	ctx, paths, j, raw, w, _ := testWalletCatchUpSetup(t)
	paths.Utxo.SetTipHeightForTest(0)
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	paths.ContiguousRawHeight = func() int64 { return tip }
	if got := w.MaxScannedBlockHeight(); got >= tip {
		t.Fatalf("fixture wallet cursor=%d must trail body tip %d", got, tip)
	}
	done := make(chan [2]int64, 1)
	paths.WalletRescanBlocksThrough = func(start, end int64) error {
		done <- [2]int64{start, end}
		return nil
	}
	StartWalletCatchUpRescan(ctx, paths, j, raw, w)
	select {
	case rangeH := <-done:
		if rangeH[0] != 0 {
			t.Fatalf("rescan start=%d want 0", rangeH[0])
		}
		if rangeH[1] != tip {
			t.Fatalf("rescan end=%d want stored tip %d (chainActive=0 must not cap wallet-first scan)", rangeH[1], tip)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out: wallet catch-up must run while chainActive lags stored bodies")
	}
}

func TestWalletCatchUpWaitForUnlockDoesNotSkip(t *testing.T) {
	if !walletCatchUpWaitForUnlock(wallet.ErrEncryptedSessionMissing) {
		t.Fatal("missing session must wait")
	}
	if !walletCatchUpWaitForUnlock(wallet.ErrWalletLocked) {
		t.Fatal("locked wallet must wait")
	}
	if walletCatchUpWaitForUnlock(nil) {
		t.Fatal("nil error must not wait")
	}
}

func TestWalletCatchUpFailForwardStuckHeight(t *testing.T) {
	_, _, _, _, w, _ := testWalletCatchUpSetup(t)
	walletCatchUpStuck.mu.Lock()
	walletCatchUpStuck.start = 0
	walletCatchUpStuck.fails = 0
	walletCatchUpStuck.mu.Unlock()
	t.Cleanup(func() {
		walletCatchUpStuck.mu.Lock()
		walletCatchUpStuck.start = 0
		walletCatchUpStuck.fails = 0
		walletCatchUpStuck.mu.Unlock()
	})
	if walletCatchUpFailForwardStuckHeight(w, 7) {
		t.Fatal("first failure must not skip the height")
	}
	if walletCatchUpFailForwardStuckHeight(w, 7) {
		t.Fatal("second failure must not skip the height")
	}
	if !walletCatchUpFailForwardStuckHeight(w, 7) {
		t.Fatal("third failure must advance the cursor")
	}
	if got := w.MaxScannedBlockHeight(); got != 7 {
		t.Fatalf("cursor=%d want 7 after fail-forward", got)
	}
}

func TestWalletCatchUpOwnsDiskFlag(t *testing.T) {
	walletCatchUpOwnsDisk.Store(true)
	if !WalletCatchUpOwnsDisk() {
		t.Fatal("disk flag must be visible to connect catch-up")
	}
	walletCatchUpOwnsDisk.Store(false)
	if WalletCatchUpOwnsDisk() {
		t.Fatal("disk flag must clear")
	}
}
