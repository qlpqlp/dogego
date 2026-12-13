// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

// TestLowestMissingForIBDDownloadFirstKeepsContiguousHole ensures getdata targets
// contiguous+1 during download-first IBD even when UTXO connect frontier is nearby.
func TestLowestMissingForIBDDownloadFirstKeepsContiguousHole(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 534_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	utxo := store.NewUtxoCache()
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, utxo)
	bs.SeedContiguousTip(500)
	if !shouldSkipDiskBodyProbe(bs) {
		t.Fatal("expected skipDisk / download-first gates")
	}
	// PreferConnect collapses when connectNext is within blockDownloadWindow of the hole.
	if collapsed := PreferConnectFrontierMissing(j, rs, 501, 1, chain.MainnetDogecoin); collapsed != 1 {
		t.Fatalf("sanity: PreferConnect collapsed=%d want 1", collapsed)
	}
	low, err := LowestMissingForIBD(j, rs, 500, 534_000, bs)
	if err != nil {
		t.Fatal(err)
	}
	if low != 501 {
		t.Fatalf("download-first low=%d want contiguous+1=501 (must not use PreferConnect)", low)
	}
}

func TestOrphanHoleReclaimCancelsHungBatchesWithAhead(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 50
	bs.contiguousMu.Unlock()

	canceled := 0
	raw := &progressiveRawState{
		inFlight:          map[int64][32]byte{60: {}, 61: {}},
		inFlightLane:      map[int64]int{60: 1, 61: 2},
		laneAddr:          map[int]string{1: "1.1.1.1:22556", 2: "2.2.2.2:22556"},
		syncWorkers:       4,
		lastTip:           5000,
		orphanHoleSince:   time.Now().Add(-blockStallingTimeoutBodyIBDFloor - time.Second),
		softStallFrontier: -1,
		activeBatch: map[int]*batchSlot{
			1: {cancel: func() { canceled++ }},
			2: {cancel: func() { canceled++ }},
		},
	}
	peer, stalled := raw.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if stalled || peer != "" {
		t.Fatalf("must not hard-stall, peer=%q stalled=%v", peer, stalled)
	}
	if canceled != 2 {
		t.Fatalf("canceled=%d want 2 hung activeBatch slots when hole free with ahead", canceled)
	}
	if len(raw.activeBatch) != 0 {
		t.Fatalf("activeBatch must be empty, got %d", len(raw.activeBatch))
	}
}
