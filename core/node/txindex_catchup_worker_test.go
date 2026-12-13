// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"testing"
	"time"

	"dogego/chain"
	"dogego/store"
)

func TestTxIndexCatchUpWorkerIndexesDuringIBD(t *testing.T) {
	dir := t.TempDir()
	blockRaw, hash := store.TestMinimalBlock()
	j, err := store.OpenHeaderJournal(dir+"/headers.bin", blockRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err := j.AppendHeaders([][]byte{blockRaw[:80]}); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	txIx, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw.EnableTxIndexing(txIx, true)
	for h := int64(0); h <= 10; h++ {
		if err := raw.Put(hash, blockRaw); err != nil {
			t.Fatal(err)
		}
	}
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, params, raw, txIx, nil)
	bs.contiguousTip = 10
	last := int64(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTxIndexCatchUpWorker(ctx, bs, j, raw, &last, nil, nil)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if last >= 10 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if last < 10 {
		t.Fatalf("lastTx=%d want >=10 after catch-up worker", last)
	}
	if got := TxIndexThrough(); got < 10 {
		t.Fatalf("TxIndexThrough=%d want >=10", got)
	}
}

// testOnlyRepeatedBlockChain is a test-only fixture: n+1 headers and bodies that all
// reuse one minimal block, enough to drive the catch-up control plane.
func testOnlyRepeatedBlockChain(t *testing.T, n int, contiguous int64) (*BlockStoreCtx, *store.HeaderJournal, *store.RawBlockStore) {
	t.Helper()
	dir := t.TempDir()
	blockRaw, hash := store.TestMinimalBlock()
	j, err := store.OpenHeaderJournal(dir+"/headers.bin", blockRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if err := j.AppendHeaders([][]byte{blockRaw[:80]}); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	txIx, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw.EnableTxIndexing(txIx, true)
	if err := raw.Put(hash, blockRaw); err != nil {
		t.Fatal(err)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, raw, txIx, nil)
	bs.contiguousTip = contiguous
	return bs, j, raw
}

func TestSecondaryIndexIgnoresTipRelayInFlight(t *testing.T) {
	inFlight := func() bool { return true }
	atTip, _, _ := testOnlyRepeatedBlockChain(t, 10, 10)
	if secondaryIndexDownloadBusy(atTip, inFlight) {
		t.Fatal("waiting for the next tip block must not hold index catch-up")
	}
	behind, _, _ := testOnlyRepeatedBlockChain(t, 10, 5)
	if !secondaryIndexDownloadBusy(behind, inFlight) {
		t.Fatal("in-flight body download behind the header tip must hold index catch-up")
	}
	if secondaryIndexDownloadBusy(behind, func() bool { return false }) {
		t.Fatal("no download in flight should not hold index catch-up")
	}
}

func TestTxIndexCatchUpRunsSeveralBatchesPerTick(t *testing.T) {
	const tip = 8 * indexCatchUpBatchSize
	bs, j, raw := testOnlyRepeatedBlockChain(t, tip, tip)
	last := int64(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTxIndexCatchUpWorker(ctx, bs, j, raw, &last, nil, nil)
	// One batch per tick needs 8 ticks (at least 4s); the tick budget needs far fewer.
	deadline := time.Now().Add(3500 * time.Millisecond)
	for time.Now().Before(deadline) && last < tip {
		time.Sleep(50 * time.Millisecond)
	}
	if last < tip {
		t.Fatalf("lastTx=%d want %d within one tick budget", last, tip)
	}
}

func TestTxIndexCatchUpYieldsWhenDownloadBusy(t *testing.T) {
	dir := t.TempDir()
	blockRaw, hash := store.TestMinimalBlock()
	j, err := store.OpenHeaderJournal(dir+"/headers.bin", blockRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendHeaders([][]byte{blockRaw[:80]}); err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	txIx, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw.EnableTxIndexing(txIx, true)
	_ = raw.Put(hash, blockRaw)
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, raw, txIx, nil)
	bs.contiguousTip = 0
	last := int64(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTxIndexCatchUpWorker(ctx, bs, j, raw, &last, func() bool { return true }, nil)
	time.Sleep(800 * time.Millisecond)
	if last >= 0 {
		t.Fatalf("expected yield while downloadBusy; last=%d", last)
	}
}

func TestTxIndexCatchUpYieldsUntilWallet(t *testing.T) {
	dir := t.TempDir()
	blockRaw, hash := store.TestMinimalBlock()
	j, err := store.OpenHeaderJournal(dir+"/headers.bin", blockRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendHeaders([][]byte{blockRaw[:80]}); err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	txIx, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw.EnableTxIndexing(txIx, true)
	_ = raw.Put(hash, blockRaw)
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, raw, txIx, nil)
	bs.contiguousTip = 0
	last := int64(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTxIndexCatchUpWorker(ctx, bs, j, raw, &last, nil, func() int64 { return -1 })
	time.Sleep(800 * time.Millisecond)
	if last >= 0 {
		t.Fatalf("expected yield while wallet behind contiguous; last=%d", last)
	}
}
