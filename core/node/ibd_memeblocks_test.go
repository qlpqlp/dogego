// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestMemeBlocksHoleRaceWaitAllowsReclaim(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 80; i++ {
		prev, _ := j.ReadHeaderAt(int64(i))
		h := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(h[4:36], ph[:])
		h[76] ^= byte(i + 1)
		if err := j.AppendHeaders([][]byte{h}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	var s progressiveRawState
	s.SetSyncParallelism(2)
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	bs.noteBlockStoredAt(0)
	s.inFlight = map[int64][32]byte{1: {}}
	s.inFlightLane = map[int64]int{1: 1}
	s.inFlightAt = map[int64]time.Time{1: time.Now().Add(-holeRaceWait - time.Millisecond)}

	b, ok := s.claimBatch(bs, 0)
	if !ok {
		t.Fatal("expected claim after holeRaceWait")
	}
	found := false
	for _, h := range b.heights {
		if h == 1 {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected height 1 re-claimed after holeRaceWait, got %v", b.heights)
	}
}

func TestMemeBlocksNearHoleInFlightTimeout(t *testing.T) {
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{10: {}, 50: {}},
		inFlightLane: map[int64]int{10: 0, 50: 1},
		inFlightAt: map[int64]time.Time{
			10: time.Now().Add(-asyncBodyClaimKeep - time.Second),
			50: time.Now().Add(-5 * time.Second), // ahead: still within aheadInFlightTimeout
		},
	}
	freed := 0
	s.mu.Lock()
	freed = s.expireStaleInFlightLocked(9)
	s.mu.Unlock()
	if freed != 1 {
		t.Fatalf("freed=%d want 1 (near-hole 8s timeout)", freed)
	}
	if _, ok := s.inFlight[10]; ok {
		t.Fatal("height 10 should expire after asyncBodyClaimKeep")
	}
	if _, ok := s.inFlight[50]; !ok {
		t.Fatal("height 50 should remain within aheadInFlightTimeout")
	}
}

func TestMemeBlocksBodyIBDBudgetBatchRefill(t *testing.T) {
	if ibdGetDataBatch != 128 {
		t.Fatalf("getdata batch=%d want 128", ibdGetDataBatch)
	}
	if ibdPeerInFlightMax != 256 {
		t.Fatalf("peer budget=%d want 256", ibdPeerInFlightMax)
	}
	if minInFlightBlocks != 32 {
		t.Fatalf("minInFlightBlocks=%d want 32", minInFlightBlocks)
	}
	if maxIBDFetchWindow != 4096 {
		t.Fatalf("fetch window=%d want 4096", maxIBDFetchWindow)
	}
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
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(3085)
	s := &progressiveRawState{syncWorkers: 8, laneAddr: map[int]string{0: "1.2.3.4:22556"}}
	if got := s.peerInFlightBudget(bs, 0); got != 256 {
		t.Fatalf("body-IBD budget=%d want 256", got)
	}
	if got := EffectiveProgressiveBatchSizeForIBD(bs, 8); got != 128 {
		t.Fatalf("body-IBD batch=%d want 128", got)
	}
	if !shouldRefillGetDataAt(32, 256) {
		t.Fatal("at 32/256 room is 224; MemeBlocks keeps filling a full getdata batch")
	}
	if !shouldRefillGetDataAt(31, 256) {
		t.Fatal("below minInFlightBlocks must refill")
	}
	if shouldRefillGetDataAt(129, 256) {
		t.Fatal("at 129/256 room < getdataBatch must stop topping up")
	}
}

func TestMemeBlocksWriteBehindCollapsesToHoleRace(t *testing.T) {
	s := &progressiveRawState{softStallFrontier: -1}
	// When write-behind pressure forces hole-only claims, holeFill uses holeRace
	// for Core-sized budgets and full getdata batch only when batchCap is fat.
	if got := s.holeFillBatchSize(100, progressiveBatchSize); got != holeRace {
		t.Fatalf("pressure hole batch=%d want holeRace=%d", got, holeRace)
	}
	if holeRace != 16 {
		t.Fatalf("holeRace=%d want 16", holeRace)
	}
}

func TestMemeBlocksRotateStalledHolePeers(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 10_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(100)
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{101: {}, 102: {}, 500: {}},
		inFlightLane: map[int64]int{101: 0, 102: 0, 500: 1},
		inFlightAt:   map[int64]time.Time{101: time.Now(), 102: time.Now(), 500: time.Now()},
		laneAddr:     map[int]string{0: "1.2.3.4:22556", 1: "5.6.7.8:22556"},
		activeBatch:  map[int]*batchSlot{},
		lastStoredAt: time.Now().Add(-ibdMaxStallDuration - time.Second),
	}
	n := s.rotateStalledHolePeers(bs, nil, nil)
	if n != 1 {
		t.Fatalf("rotated=%d want 1 (hole peer only)", n)
	}
	if _, ok := s.inFlight[101]; ok {
		t.Fatal("hole height 101 should be freed")
	}
	if _, ok := s.inFlight[102]; ok {
		t.Fatal("hole height 102 should be freed")
	}
	if _, ok := s.inFlight[500]; !ok {
		t.Fatal("ahead height 500 on other lane should remain when hole peers exist")
	}
}
