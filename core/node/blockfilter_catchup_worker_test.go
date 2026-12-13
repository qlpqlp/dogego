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

func TestBlockFilterCatchUpWorkerIndexesDuringIBD(t *testing.T) {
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
	for h := int64(0); h <= 10; h++ {
		if err := raw.Put(hash, blockRaw); err != nil {
			t.Fatal(err)
		}
	}
	txIx, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	filterIx, err := store.OpenBlockFilterIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, params, raw, txIx, nil)
	bs.contiguousTip = 10
	if err := txIx.SetIndexedThrough(10); err != nil {
		t.Fatal(err)
	}
	last := int64(5)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startBlockFilterCatchUpWorker(ctx, bs, j, raw, filterIx, txIx, &last, nil, nil)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if last >= 10 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if last < 10 {
		t.Fatalf("lastFilter=%d want >=10 after catch-up worker", last)
	}
}

func TestBlockFilterCatchUpStopsAtTxIndexWatermark(t *testing.T) {
	dir := t.TempDir()
	// Test-only fixture: one minimal valid block repeated at every height.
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
	if err := raw.Put(hash, blockRaw); err != nil {
		t.Fatal(err)
	}
	txIx, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	filterIx, err := store.OpenBlockFilterIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, params, raw, txIx, nil)
	bs.contiguousTip = 10
	if err := txIx.SetIndexedThrough(7); err != nil {
		t.Fatal(err)
	}
	last := int64(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startBlockFilterCatchUpWorker(ctx, bs, j, raw, filterIx, txIx, &last, nil, nil)
	time.Sleep(1500 * time.Millisecond)
	cancel()
	if last != 7 {
		t.Fatalf("lastFilter=%d want 7 (tx index watermark)", last)
	}
}

func TestFilterRepairCeiling(t *testing.T) {
	cases := []struct{ filter, tx, want int64 }{
		{-1, 100, -1},
		{50, 100, 50},
		{100, 50, 50},
		{10, -1, -1},
	}
	for _, c := range cases {
		if got := filterRepairCeiling(c.filter, c.tx); got != c.want {
			t.Fatalf("filterRepairCeiling(%d, %d) = %d want %d", c.filter, c.tx, got, c.want)
		}
	}
}
