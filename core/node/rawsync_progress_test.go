// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestProgressiveRawStateParallelClaim(t *testing.T) {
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
	for i := 0; i < 160; i++ {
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
	var s progressiveRawState
	s.InitFromCheckpoint(dir, 160, -1)
	t.Cleanup(s.WaitCheckpointFlush)
	s.SetSyncParallelism(2)
	p, _ := chain.ParamsFor(chain.MainnetDogecoin)
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	bs.SeedContiguousTip(0)

	b1, ok := s.claimBatch(bs, 0)
	if !ok || len(b1.heights) == 0 {
		t.Fatalf("claim1 ok=%v n=%d", ok, len(b1.heights))
	}
	b2, ok := s.claimBatch(bs, 1)
	if !ok || len(b2.heights) == 0 {
		t.Fatalf("claim2 ok=%v n=%d", ok, len(b2.heights))
	}
	for _, h := range b1.heights {
		for _, h2 := range b2.heights {
			if h == h2 {
				t.Fatalf("overlap height %d", h)
			}
		}
	}
	s.finishBatch(bs, b1, 0, nil)
	s.finishBatch(bs, b2, 0, nil)
}

func TestClaimBatch_staleNextProbeStillFillsFromLowestMissing(t *testing.T) {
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
	for i := 0; i < 30; i++ {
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
	var s progressiveRawState
	s.nextProbe = 25 // stale checkpoint ahead of the real gap at height 1
	s.SetSyncParallelism(3)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	b, ok := s.claimBatch(bs, 0)
	if !ok || len(b.heights) == 0 {
		t.Fatalf("claim ok=%v n=%d", ok, len(b.heights))
	}
	if b.heights[0] != 1 {
		t.Fatalf("first claimed height %d want 1 (stale nextProbe must not skip the frontier)", b.heights[0])
	}
}

func TestClaimBatch_frontierFirstAllowsAssistLaneID(t *testing.T) {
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
	for i := 0; i < 600; i++ {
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
	s.SetSyncParallelism(4)
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	b, ok := s.claimBatch(bs, 2)
	if !ok || len(b.heights) == 0 {
		t.Fatalf("assist lane claim ok=%v n=%d", ok, len(b.heights))
	}
	if b.heights[0] != 1 {
		t.Fatalf("first height %d want 1 (frontier-first, not stripe 2)", b.heights[0])
	}
}

func TestClaimBatch_frontierFirstPipelinesNextLane(t *testing.T) {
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
	for i := 0; i < 600; i++ {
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
	s.SetSyncParallelism(4)
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	a, ok := s.claimBatch(bs, 0)
	if !ok || len(a.heights) == 0 {
		t.Fatalf("lane 0 claim ok=%v n=%d", ok, len(a.heights))
	}
	b, ok := s.claimBatch(bs, 2)
	if !ok || len(b.heights) == 0 {
		t.Fatalf("lane 2 should claim (hole race or ahead), ok=%v n=%d", ok, len(b.heights))
	}
	// Core shared tip window: assists may race contiguous+1 with the primary.
	// Only treat non-hole heights as must-be-disjoint.
	hole := a.heights[0]
	for _, h := range b.heights {
		if h == hole {
			continue
		}
		for _, ah := range a.heights {
			if ah == hole {
				continue
			}
			if h == ah {
				t.Fatalf("lane 2 height %d overlaps lane 0 non-hole claim %v", h, a.heights)
			}
		}
	}
}

func TestClaimBatch_concurrentLanesGetDistinctRanges(t *testing.T) {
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
	for i := 0; i < 600; i++ {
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
	s.SetSyncParallelism(4)
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	type res struct {
		c  rawBatchClaim
		ok bool
	}
	out := make([]res, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); out[0].c, out[0].ok = s.claimBatch(bs, 0) }()
	go func() { defer wg.Done(); out[1].c, out[1].ok = s.claimBatch(bs, 2) }()
	wg.Wait()
	if !out[0].ok || !out[1].ok {
		t.Fatalf("concurrent claims ok=%v/%v (race used to leave the second lane empty)", out[0].ok, out[1].ok)
	}
	// MemeBlocks hole race: contiguous+1..+holeRace may be claimed by multiple lanes.
	holeLo := int64(1)
	holeHi := holeLo + int64(holeRace) - 1
	seen := map[int64]int{}
	for i, r := range out {
		for _, h := range r.c.heights {
			if h >= holeLo && h <= holeHi {
				continue
			}
			if prev, dup := seen[h]; dup {
				t.Fatalf("height %d claimed by lane %d and %d", h, prev, i)
			}
			seen[h] = i
		}
	}
	total := len(out[0].c.heights) + len(out[1].c.heights)
	if total < 2 {
		t.Fatalf("want both lanes to hold heights, got %d total", total)
	}
}

func TestPrepareAtStartup_claimsGenesisWhenMissing(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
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
	var s progressiveRawState
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	s.PrepareAtStartup(bs)
	// Core LoadGenesisBlock: genesis comes from chainparams, so download starts at 1.
	if NeedsGenesisBlock(bs) {
		t.Fatal("startup must store the chainparams genesis body")
	}
	if s.nextProbe != 1 {
		t.Fatalf("nextProbe %d want 1 (genesis stored locally)", s.nextProbe)
	}
	b, ok := s.claimBatch(bs, 0)
	if !ok || len(b.heights) == 0 || b.heights[0] != 1 {
		t.Fatalf("claim after genesis ok=%v heights=%v", ok, b.heights)
	}
}

func TestClaimBatch_skipsStoredHolesInFrontierWindow(t *testing.T) {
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
	putAt := func(height int64) {
		t.Helper()
		hdr, err := j.ReadHeaderAt(height)
		if err != nil {
			t.Fatal(err)
		}
		raw := store.MakeTestBlockRaw(t, hdr)
		if err := rs.Put(pow.BlockHashLE(hdr), raw); err != nil {
			t.Fatal(err)
		}
	}
	putAt(0)
	putAt(2)
	putAt(4)
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	var s progressiveRawState
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	bs.noteBlockStoredAt(0)
	b, ok := s.claimBatch(bs, 0)
	if !ok || len(b.heights) < 3 {
		t.Fatalf("claim ok=%v n=%d want several hole heights, got %v", ok, len(b.heights), b.heights)
	}
	if b.heights[0] != 1 {
		t.Fatalf("first claimed %d want 1 (lowest hole)", b.heights[0])
	}
	for i := 1; i < len(b.heights); i++ {
		if b.heights[i] <= b.heights[i-1] {
			t.Fatalf("heights not increasing: %v", b.heights)
		}
		if b.heights[i]%2 == 0 && b.heights[i] <= 4 {
			// Download-first IBD skips the per-height disk probe; the getdata
			// path drops stored hashes so the body is never re-fetched.
			if !shouldSkipDiskBodyProbe(bs) {
				t.Fatalf("claimed already-stored height %d outside download-first IBD", b.heights[i])
			}
			if !bs.rawBodyPresent(b.hashes[i], b.heights[i]) {
				t.Fatalf("stored height %d must read as present so getdata drops it", b.heights[i])
			}
		}
	}
	want := map[int64]bool{1: true, 3: true, 5: true}
	for h := range want {
		found := false
		for _, got := range b.heights {
			if got == h {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing hole %d in claim %v", h, b.heights)
		}
	}
}

func TestClaimBatch_skipsBusyMiddleKeepsLaterHeights(t *testing.T) {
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
	s.inFlight = map[int64][32]byte{2: {}}
	// Hold the busy height on another lane so reserveHoleClaimSlotsLocked on lane 0
	// does not free it while preparing tip+1 capacity. Fresh inFlightAt keeps the
	// MemeBlocks hole race from re-claiming within holeRaceWait.
	s.inFlightLane = map[int64]int{2: 1}
	s.inFlightAt = map[int64]time.Time{2: time.Now()}
	b, ok := s.claimBatch(bs, 0)
	if !ok || len(b.heights) < 2 {
		t.Fatalf("claim ok=%v n=%d heights=%v", ok, len(b.heights), b.heights)
	}
	for _, h := range b.heights {
		if h == 2 {
			t.Fatalf("claimed in-flight height 2 within holeRaceWait: %v", b.heights)
		}
	}
	if b.heights[0] != 1 {
		t.Fatalf("first %d want 1", b.heights[0])
	}
	foundLater := false
	for _, h := range b.heights {
		if h > 2 {
			foundLater = true
			break
		}
	}
	if !foundLater {
		t.Fatalf("truncated at busy height 2 instead of claiming later holes: %v", b.heights)
	}
}

func TestClaimBatch_freeHoleNotSkippedByAheadInFlight(t *testing.T) {
	// Regression: claimBatch used to set lowMissing = min(inFlight). With the contiguous
	// hole free and only ahead heights claimed, that skipped the hole forever.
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
	appendFakeHeaderChain(t, j, g80[:], 4000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(1000)
	var s progressiveRawState
	s.SetSyncParallelism(8)
	s.inFlight = make(map[int64][32]byte)
	s.inFlightLane = make(map[int64]int)
	// Ahead claims only - hole at 1001 is free.
	for h := int64(1002); h <= 1002+200; h++ {
		s.inFlight[h] = [32]byte{}
		s.inFlightLane[h] = 1
	}
	b, ok := s.claimBatch(bs, 0)
	if !ok {
		t.Fatal("expected claim of free contiguous hole")
	}
	if b.heights[0] != 1001 {
		t.Fatalf("first height %d want 1001 (hole must not be skipped for min ahead in-flight)", b.heights[0])
	}
}

func TestClaimBatch_prunesStaleInFlightBelowContiguous(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 3000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(2000)
	var s progressiveRawState
	s.SetSyncParallelism(4)
	s.inFlight = map[int64][32]byte{50: {}, 100: {}, 2001: {}}
	s.inFlightLane = map[int64]int{50: 2, 100: 2, 2001: 3}
	b, ok := s.claimBatch(bs, 0)
	if !ok {
		t.Fatal("expected claim")
	}
	if _, ok := s.inFlight[50]; ok {
		t.Fatal("stale in-flight below contiguous must be pruned")
	}
	if _, ok := s.inFlight[100]; ok {
		t.Fatal("stale in-flight below contiguous must be pruned")
	}
	if b.heights[0] != 2001 && b.heights[0] != 2002 {
		// 2001 may still be held by another lane; first free hole is then 2002.
		if _, busy := s.inFlight[2001]; busy && b.heights[0] == 2002 {
			return
		}
		t.Fatalf("first height %d; want frontier near 2001", b.heights[0])
	}
}

func TestPeerMissedHeightSkipsThatPeerForHeight(t *testing.T) {
	s := &progressiveRawState{
		laneAddr: map[int]string{0: "peer-a:22556", 1: "peer-b:22556"},
	}
	s.mu.Lock()
	s.noteHeightPeerMissLocked(1001, "peer-a:22556")
	if !s.peerMissedHeightLocked(1001, "peer-a:22556") {
		t.Fatal("peer-a must be marked missed for 1001")
	}
	if s.peerMissedHeightLocked(1001, "peer-b:22556") {
		t.Fatal("peer-b must still be allowed to claim 1001")
	}
	if s.peerMissedHeightLocked(1002, "peer-a:22556") {
		t.Fatal("peer-a must still claim other heights")
	}
	// Expired entries clear on check.
	s.heightPeerMiss[1001]["peer-a:22556"] = time.Now().Add(-time.Second)
	if s.peerMissedHeightLocked(1001, "peer-a:22556") {
		t.Fatal("expired miss must not skip peer")
	}
	s.mu.Unlock()
}

func TestPlanClaimRangeSkipsMissedPeerHeight(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 200)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(50)
	s := &progressiveRawState{
		laneAddr:     map[int]string{0: "miss-peer:22556"},
		syncWorkers:  2,
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
	}
	s.mu.Lock()
	s.noteHeightPeerMissLocked(51, "miss-peer:22556")
	s.mu.Unlock()
	claim := s.planClaimRange(bs, j, rs, 51, 51, 80, 80, 51, 0, 2)
	if len(claim.heights) == 0 {
		t.Fatal("expected claim of heights after missed hole")
	}
	for _, h := range claim.heights {
		if h == 51 {
			t.Fatalf("missed peer must not reclaim height 51: %v", claim.heights)
		}
	}
	if claim.heights[0] != 52 {
		t.Fatalf("first height %d want 52", claim.heights[0])
	}
}

func TestPickParallelChunkClaimFallsThroughWhenHolePlanEmpty(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 4000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(1000)
	lowMissing := int64(1001)
	workers := 4
	batchCap := progressiveBatchSize
	s := &progressiveRawState{
		syncWorkers:  workers,
		laneAddr:     map[int]string{0: "hole-miss:22556"},
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
		softStallFrontier: -1,
	}
	// Miss the entire hole-fill window for lane 0 so hole planClaimRange returns empty.
	holeBatch := s.holeFillBatchSize(lowMissing, batchCap)
	s.mu.Lock()
	for h := lowMissing; h < lowMissing+int64(holeBatch); h++ {
		s.noteHeightPeerMissLocked(h, "hole-miss:22556")
	}
	s.mu.Unlock()
	downloadTip := lowMissing + int64(workers*batchCap*4)
	claim := s.pickParallelChunkClaim(bs, j, rs, 0, workers, batchCap, lowMissing, lowMissing, downloadTip, downloadTip)
	if len(claim.heights) == 0 {
		t.Fatal("empty hole plan must fall through to ahead stripes, not return permanently empty")
	}
	for _, h := range claim.heights {
		if h >= lowMissing && h < lowMissing+int64(holeBatch) {
			t.Fatalf("claimed missed hole height %d in %v", h, claim.heights)
		}
	}
}

// writeTestCoverageBodyFile is TEST-ONLY. It plants a sized *.bin so HasStoredBody /
// contiguous-cache unit tests can exercise disk-coverage logic without a full P2P block.
// It is not consensus-valid and MUST NEVER be copied into production store/IBD paths.
// Live DogeGo only persists bodies from peer payloads via RawBlockStore.Put / PutValidated.
func writeTestCoverageBodyFile(t *testing.T, j *store.HeaderJournal, rs *store.RawBlockStore, h int64) {
	t.Helper()
	hdr, err := j.ReadHeaderAt(h)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 200)
	copy(body[:80], hdr)
	hash := pow.BlockHashLE(hdr)
	name := hex.EncodeToString(hash[:]) + ".bin"
	if err := os.WriteFile(filepath.Join(rs.Dir(), name), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Contiguous cache behind consecutive stored bodies: claimBatch prep must refresh so the
// hole advances past already-stored heights instead of empty-claim freezing.
func TestClaimBatchRefreshContiguousBehindStoredBodies(t *testing.T) {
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
	appendFakeHeaderChain(t, j, genesisRaw[:80], 20)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(50)
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, utxo)
	bs.SeedContiguousTip(0)
	for h := int64(1); h <= 8; h++ {
		writeTestCoverageBodyFile(t, j, rs, h)
	}
	if got := bs.ContiguousRawHeight(); got != 0 {
		t.Fatalf("contiguous=%d want 0 before claimBatch", got)
	}
	s := &progressiveRawState{syncWorkers: 1, inFlight: map[int64][32]byte{}, inFlightLane: map[int64]int{}}
	_, ok := s.claimBatch(bs, 0)
	if got := bs.ContiguousRawHeight(); got != 8 {
		t.Fatalf("after claimBatch prep contiguous=%d want 8", got)
	}
	// With bodies through 8 and headers through 20, a claim may succeed for height 9+.
	if !ok {
		// Empty is OK only if idleFull after catching tip; here tip is ahead so expect claim.
		t.Fatal("expected claim after contiguous caught up to stored bodies")
	}
}

// planClaimRange must extend contiguous when tip+1 already has a stored body (skip without
// leave the hole permanently unclaimed).
func TestPlanClaimRangeExtendsWhenHoleHasStoredBody(t *testing.T) {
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
	appendFakeHeaderChain(t, j, genesisRaw[:80], 15)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(0)
	for h := int64(1); h <= 4; h++ {
		writeTestCoverageBodyFile(t, j, rs, h)
	}
	s := &progressiveRawState{syncWorkers: 1, inFlight: map[int64][32]byte{}, inFlightLane: map[int64]int{}}
	claim := s.planClaimRange(bs, j, rs, 1, 1, 15, 15, 1, 0, 1)
	if got := bs.ContiguousRawHeight(); got != 4 {
		t.Fatalf("planClaimRange must extend contiguous to %d got %d", 4, got)
	}
	if len(claim.heights) == 0 {
		t.Fatal("expected claim after stored stretch")
	}
	if claim.heights[0] != 5 {
		t.Fatalf("first claimed height %d want 5 (after stored 1..4)", claim.heights[0])
	}
}
