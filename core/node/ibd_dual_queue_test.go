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

func TestShouldUseParallelBatchChunksDuringFrontierFirst(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, genesisRaw[:80], 5000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(0)
	if !shouldFillContiguousFrontierFirst(bs, 1) {
		t.Fatal("expected frontier-first at height 1 with large header gap")
	}
	if !shouldUseParallelBatchChunks(bs, 1) {
		t.Fatal("dual-queue: ahead stripes must stay enabled during deep frontier-first IBD")
	}
}

func TestRebalanceHoleFreeKeepsAheadInFlight(t *testing.T) {
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
		syncWorkers:  2,
		laneAddr:     map[int]string{0: "a:1", 1: "b:1"},
	}
	// Saturate lane 0 with ahead heights; hole 101 free.
	for h := int64(200); h < 280; h++ {
		s.inFlight[h] = [32]byte{byte(h)}
		s.inFlightLane[h] = 0
	}
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	g80, _ := pow.Header80FromParams(p)
	dir := t.TempDir()
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, genesisRaw[:80], 400)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(100)
	s.throughputBoostUntil = time.Now().Add(time.Minute)
	before := len(s.inFlight)
	freed := s.rebalanceAheadForHoleLocked(bs)
	after := len(s.inFlight)
	if after == 0 {
		t.Fatalf("dual-queue: hole-free rebalance wiped all ahead (freed=%d before=%d)", freed, before)
	}
	// Core-sized keep window: workers*64 capped 256..1024 (was <=32 and starved IBD).
	maxKeep := s.syncWorkers * 64
	if maxKeep < 256 {
		maxKeep = 256
	}
	if maxKeep > 1024 {
		maxKeep = 1024
	}
	if after > maxKeep {
		t.Fatalf("expected ahead trimmed to <=%d when hole free, after=%d freed=%d", maxKeep, after, freed)
	}
	if after < 16 {
		t.Fatalf("expected substantial ahead retained for parallel getdata, after=%d freed=%d", after, freed)
	}
	if _, ok := s.inFlight[101]; ok {
		t.Fatal("tip+1 hole must stay unclaimed after rebalance")
	}
}

func TestCancelOneAheadOnlyBatchFreesHoleLane(t *testing.T) {
	canceled := false
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
		activeBatch:  map[int]*batchSlot{},
		syncWorkers:  2,
	}
	s.activeBatch[0] = &batchSlot{cancel: func() { canceled = true }}
	for h := int64(200); h < 210; h++ {
		s.inFlight[h] = [32]byte{byte(h)}
		s.inFlightLane[h] = 0
	}
	if n := s.cancelOneAheadOnlyBatchLocked(101); n != 1 {
		t.Fatalf("expected cancel 1 ahead-only batch, got %d", n)
	}
	if !canceled {
		t.Fatal("expected batch cancel")
	}
	if _, ok := s.activeBatch[0]; ok {
		t.Fatal("activeBatch slot should be cleared")
	}
	if len(s.inFlight) != 0 {
		t.Fatalf("ahead claims should be freed, left %d", len(s.inFlight))
	}
}

func TestIBDStallIntervalHoleFreeWithAhead(t *testing.T) {
	snap := map[string]interface{}{
		"frontier_hole_inflight":     false,
		"raw_blocks_in_flight_ahead": int64(22),
	}
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	g80, _ := pow.Header80FromParams(p)
	dir := t.TempDir()
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, genesisRaw[:80], 200)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(50)
	got := ibdStallRecoverInterval(bs, snap)
	if got != ibdStallNoBlockIntervalZeroInflight {
		t.Fatalf("hole-free+ahead should use fast stall interval, got %v", got)
	}
}

func TestBodyIBDEtaUnreliableOnShortCollapse(t *testing.T) {
	snap := map[string]interface{}{
		"blocks_per_minute":            2.0,
		"blocks_per_minute_lifetime":   120.0,
		"empty_claim_streak":           int64(5),
		"frontier_hole_inflight":       false,
		"raw_blocks_in_flight_ahead":   int64(0),
	}
	bodyIBDEtaMinutes(snap, 10000, 0)
	if _, ok := snap["body_ibd_eta_minutes"]; !ok {
		t.Fatal("expected eta")
	}
	if snap["body_ibd_eta_unreliable"] != true {
		t.Fatalf("expected unreliable eta, got %v", snap["body_ibd_eta_unreliable"])
	}
}

func TestPeerDirectoryHealthyPrefer(t *testing.T) {
	d := NewPeerDirectory(t.TempDir())
	d.Observe("1.1.1.1:22556", chain.ServiceNetwork, 100, "/Dogecoin:1.14/", "dns", true, 10, "")
	d.Observe("2.2.2.2:22556", chain.ServiceNetwork, 50, "/Dogecoin:1.14/", "dns", true, 10, "")
	d.Observe("3.3.3.3:22556", chain.ServiceNetworkLimited, 100, "/Dogecoin:1.14/", "dns", true, 10, "")
	ordered := d.PreferHealthyAddrs([]string{"3.3.3.3:22556", "2.2.2.2:22556", "1.1.1.1:22556"})
	if len(ordered) < 1 || ordered[0] != "1.1.1.1:22556" {
		t.Fatalf("healthy tip peer should be first, got %v", ordered)
	}
}
