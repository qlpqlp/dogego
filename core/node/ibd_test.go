// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"dogego/chain"
	"dogego/consensus"
	"dogego/pow"
	"dogego/rpc"
	"dogego/store"
	"dogego/wire"
)

func TestShouldDeferTxIndexOnPut(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, genesisRaw[:80], 2000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	bs.noteBlockStoredAt(0)
	if !ShouldDeferTxIndexOnPut(bs) {
		t.Fatal("want defer when headers far ahead of bodies")
	}
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	bs.contiguousMu.Lock()
	bs.contiguousTip = tip - 100 // within tipBackfillDeferGap
	bs.contiguousMu.Unlock()
	if ShouldDeferTxIndexOnPut(bs) {
		t.Fatal("want no defer when bodies nearly catch headers")
	}
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(0)
	bs.Utxo = utxo
	if !ShouldDeferTxIndexOnPut(bs) {
		t.Fatal("want defer when connect lag still large after bodies catch headers")
	}
	utxo.SetTipHeightForTest(bs.ContiguousRawHeight() - 40)
	if !ShouldDeferTxIndexOnPut(bs) {
		t.Fatal("want defer while a short stored gap is still connecting")
	}
	utxo.SetTipHeightForTest(bs.ContiguousRawHeight() - 1)
	if ShouldDeferTxIndexOnPut(bs) {
		t.Fatal("want index on the block that catches the stored tip")
	}
}

func TestShouldFillContiguousFrontierFirst(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, genesisRaw[:80], 2000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	if !shouldFillContiguousFrontierFirst(bs, 1) {
		t.Fatal("want frontier-first when only genesis is contiguous")
	}
	if !shouldFillContiguousFrontierFirst(bs, 0) {
		t.Fatal("want frontier-first at genesis (height 0)")
	}
}

func TestBodiesBehindHeaders_genesisOnly(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	if !BodiesBehindHeaders(bs) {
		t.Fatal("genesis header without genesis body should report bodies behind")
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	bs.noteBlockStoredAt(0)
	if BodiesBehindHeaders(bs) {
		t.Fatal("genesis body stored at tip 0 should not lag")
	}
}

func TestEffectiveBlockSyncWorkers(t *testing.T) {
	if g := EffectiveBlockSyncWorkers(12, 0); g != 11 {
		t.Fatalf("auto from maxoutbound 12: got %d want 11", g)
	}
	if g := EffectiveBlockSyncWorkers(8, 0); g != 7 {
		t.Fatalf("auto from maxoutbound 8: got %d want 7", g)
	}
	if g := EffectiveBlockSyncWorkers(3, 0); g != 3 {
		t.Fatalf("auto from maxoutbound 3: got %d want 3", g)
	}
	if g := EffectiveBlockSyncWorkers(8, 4); g != 4 {
		t.Fatalf("explicit 4: got %d", g)
	}
	if g := EffectiveBlockSyncWorkers(8, 99); g != maxBlockAssistWorkers {
		t.Fatalf("cap: got %d", g)
	}
	if g := EffectiveBlockSyncWorkersOpt(8, 0, true); g != maxBlockAssistWorkers {
		t.Fatalf("ibd optimize floors low maxoutbound for assist sizing: got %d want %d", g, maxBlockAssistWorkers)
	}
	if g := EffectiveBlockSyncWorkersOpt(6, 0, true); g != maxBlockAssistWorkers {
		t.Fatalf("ibd optimize with maxoutbound 6 (common desktop misconfig): got %d want %d", g, maxBlockAssistWorkers)
	}
	if g := EffectiveBlockSyncWorkersOpt(3, 0, true); g != maxBlockAssistWorkers {
		t.Fatalf("ibd optimize floors tiny outbound for assist: got %d want %d", g, maxBlockAssistWorkers)
	}
	if g := EffectiveBlockSyncWorkersOpt(32, 0, true); g != maxBlockAssistWorkers {
		t.Fatalf("ibd optimize full pool at outbound 32: got %d want %d", g, maxBlockAssistWorkers)
	}
	if g := EffectiveBlockSyncWorkersOpt(8, 4, true); g != 4 {
		t.Fatalf("explicit workers ignore optimize boost: got %d", g)
	}
}

func appendFakeHeaderChain(t *testing.T, j *store.HeaderJournal, prev []byte, count int) {
	t.Helper()
	h := append([]byte(nil), prev...)
	headers := make([][]byte, 0, count)
	for i := 0; i < count; i++ {
		h = append([]byte(nil), h...)
		binary.LittleEndian.PutUint64(h[36:44], uint64(i+1))
		cp := make([]byte, 80)
		copy(cp, h)
		headers = append(headers, cp)
	}
	if err := j.AppendHeaders(headers); err != nil {
		t.Fatal(err)
	}
}

func TestShouldDeferInboundHeaders(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, g80[:], 600)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	bs.noteBlockStoredAt(0)
	if !ShouldDeferInboundHeaders(bs) {
		t.Fatal("bodies at genesis only vs long header chain should defer inbound headers")
	}
	if ShouldAnnounceConnectedBlocks(bs) {
		t.Fatal("should not announce while bodies lag")
	}
	if ShouldDropInboundHeaders(bs, 0) {
		t.Fatal("unknown peer height must still apply inbound headers")
	}
	if ShouldDropInboundHeaders(bs, 10_000) {
		t.Fatal("peer still ahead of local tip must still apply inbound headers")
	}
	tipH, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	if ShouldDropInboundHeaders(bs, int32(tipH)) {
		t.Fatal("caught-up handshake must still apply sendheaders of new blocks (mining tip-follow)")
	}
	if ShouldDropInboundHeaders(bs, int32(tipH+1)) {
		t.Fatal("peer one header ahead must still apply tip-follow headers")
	}
	if ShouldDropInboundHeaders(bs, int32(tipH+headerCatchUpPeerLead)) {
		t.Fatal("peer within former tip+32 window must still apply headers (Core tip-follow)")
	}
	if ShouldDropInboundHeaders(nil, 6_000_000) {
		t.Fatal("drop policy must never ignore live headers")
	}
}

func TestShouldDeferTipBackfill(t *testing.T) {
	if !ShouldDeferTipBackfill(1_328_000, 1) {
		t.Fatal("large gap should defer")
	}
	if ShouldDeferTipBackfill(100, 99) {
		t.Fatal("small gap should not defer")
	}
}

func TestRangeHasMissingBlock(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := rangeHasMissingBlock(j, rs, 0, 0, 0)
	if err != nil || !missing {
		t.Fatalf("genesis body missing: missing=%v err=%v", missing, err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	missing, err = rangeHasMissingBlock(j, rs, 0, 0, 0)
	if err != nil || missing {
		t.Fatalf("genesis stored: missing=%v err=%v", missing, err)
	}
}

func TestLaneForAddr(t *testing.T) {
	var s progressiveRawState
	s.SetSyncParallelism(7)
	a := s.laneForAddr("1.2.3.4:22556")
	b := s.laneForAddr("5.6.7.8:22556")
	if a == 0 || b == 0 {
		t.Fatal("non-primary addr should not use lane 0")
	}
	if a == b {
		t.Fatalf("distinct peers must not share a getdata lane (got %d)", a)
	}
	if s.laneForAddr("1.2.3.4:22556") != a {
		t.Fatal("lane assignment must be stable for a peer")
	}
	if a < 7 || b < 7 {
		t.Fatalf("relay lanes %d,%d must start at syncWorkers=7 (assist reserves 1-6)", a, b)
	}
	if s.syncWorkers != 7 {
		t.Fatalf("relay lanes must not grow syncWorkers (got %d)", s.syncWorkers)
	}
}

func TestClaimBatchDoesNotGrowSyncWorkersForRelayLane(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/headers.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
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
	s.SetSyncParallelism(8)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	bs.noteBlockStoredAt(0)
	if _, ok := s.claimBatch(bs, 52); !ok {
		t.Fatal("relay lane should still claim via the shared frontier window")
	}
	if s.syncWorkers != 8 {
		t.Fatalf("claimBatch grew syncWorkers to %d (live node hit 53 lanes and 1h timeouts)", s.syncWorkers)
	}
}

func TestLaneForAddrPoolExhausted(t *testing.T) {
	var s progressiveRawState
	s.SetSyncParallelism(2)
	for i := 0; i < defaultMaxOutbound; i++ {
		if s.laneForAddr(fmt.Sprintf("10.0.0.%d:22556", i+1)) < 2 {
			t.Fatal("expected a relay lane")
		}
	}
	if s.laneForAddr("10.9.9.9:22556") != -1 {
		t.Fatal("relay lane pool must be bounded")
	}
	if s.syncWorkers != 2 {
		t.Fatalf("syncWorkers grew to %d", s.syncWorkers)
	}
}

func TestReleaseOrphanInFlight(t *testing.T) {
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{10: {}, 11: {}, 12: {}},
		inFlightLane: map[int64]int{10: 9, 11: 9, 12: 1},
		laneAddr:     map[int]string{1: "1.2.3.4:22556"},
		activeBatch:  map[int]*batchSlot{1: {}},
	}
	if n := s.releaseOrphanInFlight(); n != 2 {
		t.Fatalf("freed %d want 2 (lane 9 has no live peer)", n)
	}
	if _, ok := s.inFlight[12]; !ok {
		t.Fatal("live lane 1 claim must stay")
	}
}

func TestReleaseOrphanInFlightClearsDeadWindow(t *testing.T) {
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{10: {}, 11: {}, 12: {}},
		inFlightLane: map[int64]int{},
	}
	if n := s.releaseOrphanInFlight(); n != 3 {
		t.Fatalf("freed %d want 3 (no live peer, window jammed)", n)
	}
	if len(s.inFlight) != 0 {
		t.Fatalf("inFlight leftover %v", s.inFlight)
	}
}

func TestStartBatchDoesNotCancelInFlight(t *testing.T) {
	var s progressiveRawState
	parent := context.Background()
	ctx1, end1, ok := s.startBatch(1, parent, time.Minute)
	if !ok || ctx1 == nil {
		t.Fatal("first startBatch should start")
	}
	defer end1()
	_, _, ok2 := s.startBatch(1, parent, time.Minute)
	if ok2 {
		t.Fatal("second startBatch on same lane must not cancel the first")
	}
	select {
	case <-ctx1.Done():
		t.Fatal("first batch context was canceled")
	default:
	}
}

func TestShouldDeferInvBlockFetch(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, genesisRaw[:80], 10_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(genesisRaw[:80])
	_ = rs.Put(genHash, genesisRaw)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	bs.noteBlockStoredAt(0)
	const farHeight = int64(9000)
	h80, err := j.ReadHeaderAt(farHeight)
	if err != nil {
		t.Fatal(err)
	}
	farHash := pow.BlockHashLE(h80)
	farH, err := bs.Journal.HeightByBlockHashLE(farHash)
	if err != nil {
		t.Fatalf("height lookup: %v", err)
	}
	if farH != farHeight {
		t.Fatalf("far block height %d want %d (fake chain hash collision - adjust test heights)", farH, farHeight)
	}
	if !ShouldDeferInvBlockFetch(bs, farHash) {
		t.Fatalf("inv at height %d should defer (cont=%d)", farH, bs.ContiguousRawHeight())
	}
	h2, err := j.ReadHeaderAt(1)
	if err != nil {
		t.Fatal(err)
	}
	nearHash := pow.BlockHashLE(h2)
	if ShouldDeferInvBlockFetch(bs, nearHash) {
		t.Fatal("inv near frontier should not defer")
	}
	h500, err := j.ReadHeaderAt(500)
	if err != nil {
		t.Fatal(err)
	}
	if !ShouldDeferInvBlockFetch(bs, pow.BlockHashLE(h500)) {
		t.Fatal("inv far ahead of contiguous frontier should defer during forward IBD")
	}
}

func TestShouldSuppressInvTxFetchDuringIBD(t *testing.T) {
	rpc.ResetIBDExitLatchForTests()
	if ShouldSuppressInvTxFetchDuringIBD(nil) {
		t.Fatal("nil store")
	}
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, genesisRaw[:80], 600_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	bs.noteBlockStoredAt(0)
	if !ShouldSuppressInvTxFetchDuringIBD(bs) {
		t.Fatal("headers far ahead of bodies must suppress mempool inv (not only tip<500k)")
	}

	// Bodies at the header tip with no chainActive, or chainActive far behind, is still IBD.
	// Core does not fill the mempool until the active chain is current.
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(1_000)
	bs.Utxo = utxo
	bs.contiguousTip = 599_990
	rpc.SetIBDExitLatched(true)
	if !ShouldSuppressInvTxFetchDuringIBD(bs) {
		t.Fatal("chainActive far behind the header tip must suppress mempool even when bodies are caught up")
	}
	if rpc.IsIBDExitLatched() {
		t.Fatal("stale IBD-exit latch must clear while chainActive is far behind the tip")
	}

	// Near tip (within 16 blocks) on both bodies and chainActive: steady-state tip follow.
	utxo.SetTipHeightForTest(599_990)
	bs.contiguousTip = 599_990
	if ShouldSuppressInvTxFetchDuringIBD(bs) {
		t.Fatal("chainActive within 16 blocks of header tip should not suppress mempool inventory")
	}

	// Once latched to tip, falling some blocks behind (e.g. 50 blocks behind) must not suppress mempool.
	utxo.SetTipHeightForTest(599_950)
	bs.contiguousTip = 599_950
	if ShouldSuppressInvTxFetchDuringIBD(bs) {
		t.Fatal("latched tip follow: should not suppress mempool inventory when 50 blocks behind")
	}
}

func TestForwardIBDStripeTip(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	appendFakeHeaderChain(t, j, genesisRaw[:80], 2000)
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	bs.noteBlockStoredAt(0)
	tip, _ := j.TipHeight()
	hi := forwardIBDStripeTip(bs, 2, tip)
	// Frontier-first IBD uses the full body fetch window (up to maxIBDFetchWindow),
	// which past a short tip equals the header tip.
	want := tip
	if hi != want {
		t.Fatalf("forward cap hi=%d want %d (shared-window IBD past the hole)", hi, want)
	}
	lo, hi2, ok := syncStripeBounds(2, hi, 1, 3)
	if !ok || lo < 2 || hi2 > hi || lo > hi2 {
		t.Fatalf("assist stripe should stay inside forward window: %d..%d (window tip %d)", lo, hi2, hi)
	}
}

func TestSyncStripeBoundsGenesisTip(t *testing.T) {
	lo, hi, ok := syncStripeBounds(0, 0, 0, 1)
	if !ok || lo != 0 || hi != 0 {
		t.Fatalf("genesis stripe got %d..%d ok=%v", lo, hi, ok)
	}
}

func TestSyncStripeBounds(t *testing.T) {
	lo, hi, ok := syncStripeBounds(2, 101, 0, 4)
	if !ok || lo != 2 || hi != 26 {
		t.Fatalf("stripe0 got %d..%d ok=%v", lo, hi, ok)
	}
	lo, hi, ok = syncStripeBounds(2, 101, 3, 4)
	if !ok || lo != 77 || hi != 101 {
		t.Fatalf("stripe3 got %d..%d ok=%v", lo, hi, ok)
	}
}

func TestSyncBatchChunkBoundsDisjoint(t *testing.T) {
	const batch = 1000
	const workers = 4
	low, tip := int64(100), int64(100+workers*batch-1)
	seen := map[int64]int{}
	for w := 0; w < workers; w++ {
		lo, hi, ok := syncBatchChunkBounds(low, tip, w, workers, batch, 0)
		if !ok {
			t.Fatalf("worker %d: expected chunk", w)
		}
		wantLo := low + int64(w)*batch
		wantHi := wantLo + batch - 1
		if lo != wantLo || hi != wantHi {
			t.Fatalf("worker %d got %d..%d want %d..%d", w, lo, hi, wantLo, wantHi)
		}
		for h := lo; h <= hi; h++ {
			if prev, clash := seen[h]; clash {
				t.Fatalf("height %d claimed by lanes %d and %d", h, prev, w)
			}
			seen[h] = w
		}
	}
	// After finishing first chunk, lane 0 takes the next free 1000 (slot 1).
	lo, hi, ok := syncBatchChunkBounds(low, tip+batch, 0, workers, batch, 1)
	if !ok || lo != low+int64(workers)*batch || hi != lo+batch-1 {
		t.Fatalf("lane0 refill chunk got %d..%d ok=%v", lo, hi, ok)
	}
}

func TestChunkLaneForWorker(t *testing.T) {
	if got := chunkLaneForWorker(0, 6); got != 0 {
		t.Fatalf("lane0=%d", got)
	}
	if got := chunkLaneForWorker(5, 6); got != 5 {
		t.Fatalf("assist=%d", got)
	}
	if got := chunkLaneForWorker(6, 6); got < 1 || got > 5 {
		t.Fatalf("relay mapped to ahead lane, got %d", got)
	}
	if got := chunkLaneForWorker(7, 6); got < 1 || got > 5 {
		t.Fatalf("relay2 mapped to ahead lane, got %d", got)
	}
}

func TestMayClaimContiguousHoleSoftOpen(t *testing.T) {
	s := &progressiveRawState{
		laneAddr: map[int]string{
			0: "1.2.3.4:22556",
			1: "5.6.7.8:22556",
		},
		softStallFrontier: 100,
		softStallPeer:     "1.2.3.4:22556",
		softStallAt:       time.Now(),
		laneDownloadSince: map[int]time.Time{0: time.Now()},
	}
	// softStallDenyTTL is 0 (MemeBlocks): soft-stall clears on the next claim check so
	// productive peers are never blocked from tip+1 after a soft release.
	if !s.mayClaimContiguousHole(nil, 0, 6, 100, false) {
		t.Fatal("soft-stall deny TTL is 0; original staller may reclaim immediately")
	}
	if s.softStallPeer != "" {
		t.Fatal("soft-stall peer should be cleared when deny TTL is 0")
	}
	s.softStallPeer = "1.2.3.4:22556"
	s.softStallAt = time.Now()
	if !s.mayClaimContiguousHole(nil, 1, 6, 100, false) {
		t.Fatal("assist must reclaim hole after soft-stall")
	}
	s.softStallPeer = "1.2.3.4:22556"
	s.softStallAt = time.Now().Add(-30 * time.Second)
	if !s.mayClaimContiguousHole(nil, 0, 6, 100, false) {
		t.Fatal("soft-stall hole denial must expire so the peer can reclaim")
	}
	s.softStallFrontier = -1
	s.softStallPeer = ""
	s.softStallAt = time.Time{}
	s.laneDownloadSince[0] = time.Now()
	// Free hole: assists may claim even while lane0 looks "active" on ahead work.
	if !s.mayClaimContiguousHole(nil, 1, 6, 100, false) {
		t.Fatal("assist must claim free hole (lane0 active-on-ahead must not orphan contiguous+1)")
	}
	delete(s.laneDownloadSince, 0)
	if !s.mayClaimContiguousHole(nil, 1, 6, 100, false) {
		t.Fatal("assist must reclaim hole when lane0 is idle")
	}
	if !s.mayClaimContiguousHole(nil, 0, 6, 100, false) {
		t.Fatal("lane0 owns hole")
	}
}

func TestHoleFillBatchSize(t *testing.T) {
	s := &progressiveRawState{softStallFrontier: -1}
	if got := s.holeFillBatchSize(100, ibdGetDataBatch); got != ibdGetDataBatch {
		t.Fatalf("hole batch=%d want %d (MemeBlocks getdata batch during body IBD)", got, ibdGetDataBatch)
	}
	s.softStallFrontier = 100
	if got := s.holeFillBatchSize(100, ibdGetDataBatch); got != ibdGetDataBatch {
		t.Fatalf("soft-stall hole batch=%d want %d", got, ibdGetDataBatch)
	}
	if got := s.holeFillBatchSize(200, 8); got != 8 {
		t.Fatalf("hole batch must not exceed peer budget, got %d", got)
	}
	if got := s.holeFillBatchSize(100, progressiveBatchSize); got != holeRace {
		t.Fatalf("near-tip hole batch=%d want holeRace=%d", got, holeRace)
	}
}

func TestShouldRunDedicatedHeaderDespiteBodyPause(t *testing.T) {
	if ShouldRunDedicatedHeaderDespiteBodyPause(nil, 100) {
		t.Fatal("nil")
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
	bs.SeedContiguousTip(10_005)
	if !ShouldRunDedicatedHeaderDespiteBodyPause(bs, 534_800) {
		t.Fatal("peer 800 headers ahead must keep dedicated getheaders")
	}
	if !ShouldRunDedicatedHeaderDespiteBodyPause(bs, 534_001) {
		t.Fatal("any peer lead must keep dedicated getheaders for snappy tip follow")
	}
	if !ShouldRunDedicatedHeaderDespiteBodyPause(bs, 534_000) {
		t.Fatal("stale header nTime must keep dedicated getheaders even when handshake height matches")
	}
}

func TestCapBodyDownloadTipDuringReplay(t *testing.T) {
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(4985)
	bs := &BlockStoreCtx{Utxo: utxo, Params: p}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 3000
	bs.contiguousMu.Unlock()
	if got := capBodyDownloadTip(bs, 534_000); got != 4985 {
		t.Fatalf("download tip=%d want 4985 during replay", got)
	}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 4985
	bs.contiguousMu.Unlock()
	if got := capBodyDownloadTip(bs, 534_000); got != 534_000 {
		t.Fatalf("aligned tip=%d want header tip", got)
	}
}

func TestShouldPauseHeaderCatchUpForBodyIBD(t *testing.T) {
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
	bs.SeedContiguousTip(10_005)
	// Advertised tip still far ahead: keep getheaders running (headers-first).
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 6_000_000) {
		t.Fatal("headers trailing advertised peer height must keep getheaders")
	}
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 534_000) {
		t.Fatal("headers must never pause for body IBD, even when this peer height is already covered")
	}
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 534_001) {
		t.Fatal("any peer header lead must keep getheaders (mining / tip-follow)")
	}
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 0) {
		t.Fatal("unknown peer height must keep getheaders (do not pass 0 as caught-up)")
	}
	if !ShouldDeferConnectForBodyDownload(bs) {
		t.Fatal("deep body IBD must defer ConnectBlock until bodies catch headers")
	}
	if !ShouldRunHeaderAdvanceWatchdog(j, bs, 534_000) {
		t.Fatal("stale header nTime must keep the header watchdog even when handshake height matches")
	}
}

func TestShouldDeferRelayBodyFetchUntilAssistLive(t *testing.T) {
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
	bs.SeedContiguousTip(10_005)
	if !ShouldDeferConnectForBodyDownload(bs) {
		t.Fatal("fixture needs deep body IBD")
	}
	if shouldDeferRelayBodyFetch(bs, 0) {
		t.Fatal("relays must keep getdata when assist has 0 sessions")
	}
	if shouldDeferRelayBodyFetch(bs, 2) {
		t.Fatal("relays must keep getdata until assist actually has several sessions")
	}
	if !shouldDeferRelayBodyFetch(bs, minBlockAssistWorkers) {
		t.Fatal("relays may yield getdata once assist is live")
	}
}

func TestShouldPauseHeaderCatchUpForBodyIBDWaitsForAssumeValid(t *testing.T) {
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
	bs.SeedContiguousTip(10_005)
	bs.AssumeValid = consensus.NewAssumeValid("mainnet", "")
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 0) {
		t.Fatal("unknown peer height must keep getheaders")
	}
	if got := headerBodyIBDPauseMinTip(bs); got != 6_205_500 {
		t.Fatalf("pause min tip=%d want 6205500", got)
	}
	// Pinning AV does not unlock a header pause: getheaders never yields to body IBD.
	bs.AssumeValid.PinResolvedHeight(6_205_500)
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 0) {
		t.Fatal("resolved assumevalid still requires tip >= AV height before pausing headers")
	}
	bs.AssumeValid = consensus.NewAssumeValid("mainnet", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	bs.AssumeValid.PinResolvedHeight(400_000)
	if got := headerBodyIBDPauseMinTip(bs); got != 400_000 {
		t.Fatalf("pause min tip=%d want 400000", got)
	}
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 0) {
		t.Fatal("unknown peer height must not pause getheaders")
	}
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, 534_000) {
		t.Fatal("headers must keep getheaders after assumevalid; body IBD must not pause header catch-up")
	}
}

func TestEffectiveProgressiveBatchSizeForIBDDeepBodyPause(t *testing.T) {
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
	bs.SeedContiguousTip(616)
	got := EffectiveProgressiveBatchSizeForIBD(bs, 8)
	if got != ibdGetDataBatch {
		t.Fatalf("batch size during download-first body IBD got %d want %d (MemeBlocks)", got, ibdGetDataBatch)
	}
	bs.SeedContiguousTip(3085)
	got2 := EffectiveProgressiveBatchSizeForIBD(bs, 6)
	if got2 != ibdGetDataBatch {
		t.Fatalf("batch at height 3085 during download-first got %d want %d", got2, ibdGetDataBatch)
	}
}

func TestShouldRefillGetData(t *testing.T) {
	if shouldRefillGetData(minInFlightBlocks) {
		t.Fatal("at minInFlightBlocks must not refill")
	}
	if !shouldRefillGetData(minInFlightBlocks - 1) {
		t.Fatal("below minInFlightBlocks must refill")
	}
	if !shouldRefillGetData(0) {
		t.Fatal("empty in-flight queue must refill like ltcd")
	}
}

func TestGetdataRefillThresholdFatBatch(t *testing.T) {
	wantCore := (progressiveBatchSize * 3) / 4
	if getdataRefillThreshold(progressiveBatchSize) != wantCore {
		t.Fatalf("Core-sized batch threshold=%d want %d (3/4 of 16)", getdataRefillThreshold(progressiveBatchSize), wantCore)
	}
	if shouldRefillGetDataAt(wantCore, progressiveBatchSize) {
		t.Fatal("at Core refill threshold must not refill")
	}
	if !shouldRefillGetDataAt(wantCore-1, progressiveBatchSize) {
		t.Fatal("below Core refill threshold must refill to hide getdata RTT")
	}
	// Body IBD / MemeBlocks: refill floor is minInFlightBlocks (32), not quarter of budget.
	if getdataRefillThreshold(ibdGetDataBatch) != minInFlightBlocks {
		t.Fatalf("body-IBD threshold=%d want %d", getdataRefillThreshold(ibdGetDataBatch), minInFlightBlocks)
	}
	if getdataRefillThreshold(ibdPeerInFlightMax) != minInFlightBlocks {
		t.Fatalf("256-budget threshold=%d want %d", getdataRefillThreshold(ibdPeerInFlightMax), minInFlightBlocks)
	}
	if !shouldRefillGetDataAt(minInFlightBlocks-1, ibdPeerInFlightMax) {
		t.Fatal("below minInFlightBlocks must refill")
	}
	if !shouldRefillGetDataAt(minInFlightBlocks, ibdPeerInFlightMax) {
		t.Fatal("at minInFlightBlocks with room for a full getdata batch must keep filling (MemeBlocks)")
	}
	if !shouldRefillGetDataAt(ibdGetDataBatch, ibdPeerInFlightMax) {
		t.Fatal("at 128/256 room==getdataBatch must keep filling")
	}
	if shouldRefillGetDataAt(ibdGetDataBatch+1, ibdPeerInFlightMax) {
		t.Fatal("at 129/256 room < getdataBatch must stop topping up")
	}
	if shouldRefillGetDataAt(ibdPeerInFlightMax, ibdPeerInFlightMax) {
		t.Fatal("full 256 pipe must not refill")
	}
	fastTh := (ibdPeerInFlightFast * 3) / 4
	if getdataRefillThreshold(ibdPeerInFlightFast) != fastTh {
		t.Fatalf("fast-peer near-tip threshold=%d want %d", getdataRefillThreshold(ibdPeerInFlightFast), fastTh)
	}
}

func TestIBDBodyFetchWindowKeepsAllPeersBusy(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 600_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(55_657)
	const workers = 12
	win := ibdBodyFetchWindow(bs, workers)
	if win != int64(maxIBDFetchWindow) {
		t.Fatalf("fetch window=%d want %d (global adaptive IBD cap)", win, maxIBDFetchWindow)
	}
	inflated := ibdBodyFetchWindow(bs, 125)
	if inflated != int64(maxIBDFetchWindow) {
		t.Fatalf("inflated lane count window=%d want %d", inflated, maxIBDFetchWindow)
	}
	hi := forwardIBDStripeTipFor(bs, 55_658, 600_000, workers)
	if hi != 55_658+win-1 {
		t.Fatalf("stripe tip=%d want %d", hi, 55_658+win-1)
	}
}

func TestApplyGetDataRefillSkipsWhenAboveMin(t *testing.T) {
	pending := make(map[[32]byte]struct{}, minInFlightBlocks)
	for i := 0; i < minInFlightBlocks; i++ {
		pending[[32]byte{byte(i)}] = struct{}{}
	}
	called := 0
	hooks := &getdataBatchHooks{Refill: func(int) ([][32]byte, []int64) {
		called++
		return [][32]byte{{9}}, []int64{1}
	}}
	n, err := applyGetDataRefill(&MsgWriter{}, pending, map[[32]byte]int64{}, wire.InvTypeBlock, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || called != 0 {
		t.Fatalf("refill ran with a full pipe n=%d called=%d", n, called)
	}
}

func TestApplyGetDataRefillFatBudgetAsksAt32(t *testing.T) {
	pending := make(map[[32]byte]struct{}, minInFlightBlocks)
	for i := 0; i < minInFlightBlocks; i++ {
		pending[[32]byte{byte(i)}] = struct{}{}
	}
	called := 0
	hooks := &getdataBatchHooks{
		RefillBelow: ibdPeerInFlightMax,
		Refill: func(int) ([][32]byte, []int64) {
			called++
			return nil, nil
		},
	}
	n, err := applyGetDataRefill(&MsgWriter{}, pending, map[[32]byte]int64{}, wire.InvTypeBlock, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if called != 1 || n != 0 {
		t.Fatalf("fat pipe must consult refill at 32/256: called=%d n=%d", called, n)
	}
}

func TestMergeRawBatchClaims(t *testing.T) {
	base := rawBatchClaim{lo: 10, hi: 20, heights: []int64{10, 20}, hashes: [][32]byte{{1}, {2}}}
	extra := []rawBatchClaim{{lo: 21, hi: 25, heights: []int64{21, 25}, hashes: [][32]byte{{3}, {4}}}}
	got := mergeRawBatchClaims(base, extra)
	if got.hi != 25 || len(got.heights) != 4 || len(got.hashes) != 4 {
		t.Fatalf("merged claim %+v", got)
	}
}

func TestReleaseInFlightHeight(t *testing.T) {
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{100: {}, 101: {}},
		inFlightLane: map[int64]int{100: 0, 101: 0},
	}
	s.releaseInFlightHeight(100)
	if _, ok := s.inFlight[100]; ok {
		t.Fatal("height 100 still in flight")
	}
	if _, ok := s.inFlight[101]; !ok {
		t.Fatal("height 101 should remain in flight")
	}
}

func TestIdleFetchBatchesPerRound(t *testing.T) {
	clearUnknownAnnouncedHash()
	if IdleFetchBatchesPerRound(nil) != 2 {
		t.Fatal("default idle batches")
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
	appendFakeHeaderChainAfterGenesis(t, j, g80[:], 534_000, uint32(time.Now().Unix()-30))
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(616)
	if IdleFetchBatchesPerRound(bs) != 32 {
		t.Fatal("want 32 idle batches during body IBD when header nTime is fresh")
	}
}

func TestIdleFetchBatchesPerRound_headersBehindPeer(t *testing.T) {
	clearUnknownAnnouncedHash()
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
	appendFakeHeaderChainAfterGenesis(t, j, g80[:], 534_000, uint32(time.Now().Unix()-30))
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(616)
	bs.NotePeerStartHeight(534_010)
	if IdleFetchBatchesPerRound(bs) != 2 {
		t.Fatalf("peer ahead of headers must not run 32 getdata rounds, got %d", IdleFetchBatchesPerRound(bs))
	}
}

func TestBlockFetchInvTypesNoWitness(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	types := blockFetchInvTypes(p)
	if len(types) != 1 || types[0] != wire.InvTypeBlock {
		t.Fatalf("inv types=%v want MSG_BLOCK only", types)
	}
}

func TestShouldDeferConnectForBodyDownload(t *testing.T) {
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
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(54_506)
	if !ShouldDeferConnectForBodyDownload(bs) {
		t.Fatal("headers far ahead of bodies must defer connect")
	}
	bs.SeedContiguousTip(533_500)
	if ShouldDeferConnectForBodyDownload(bs) {
		t.Fatal("bodies within BLOCK_DOWNLOAD_WINDOW of header tip should connect")
	}
	if ShouldDeferConnectForBodyDownload(nil) {
		t.Fatal("nil store must not defer")
	}
}

// TestNearTipBodyCatchUpStaysAggressive ensures gap ≤ BLOCK_DOWNLOAD_WINDOW still
// pipelines getdata and skips per-height disk probes (connect may already run).
func TestNearTipBodyCatchUpStaysAggressive(t *testing.T) {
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
	const tipH = 534_000
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	// ~391 behind tip: within the connect window, still bodies-behind-headers.
	tip := int64(tipH)
	bs.SeedContiguousTip(tip - 391)
	if !BodiesBehindHeaders(bs) {
		t.Fatal("fixture needs bodies behind headers")
	}
	if ShouldDeferConnectForBodyDownload(bs) {
		t.Fatal("near-tip gap must allow ConnectBlock")
	}
	if !shouldAggressiveBodyFetch(bs) {
		t.Fatal("near-tip body catch-up must stay aggressive")
	}
	if !shouldPipelineGetData(bs) {
		t.Fatal("near-tip must pipeline getdata refill")
	}
	if !shouldSkipDiskBodyProbe(bs) {
		t.Fatal("near-tip must skip per-height disk probes")
	}
	if got := EffectiveProgressiveBatchSizeForIBD(bs, 8); got != ibdGetDataBatch {
		t.Fatalf("near-tip batch=%d want %d", got, ibdGetDataBatch)
	}
	if win := ibdBodyFetchWindow(bs, 8); win != int64(maxIBDFetchWindow) {
		t.Fatalf("near-tip fetch window=%d want %d", win, maxIBDFetchWindow)
	}
	var s progressiveRawState
	s.SetSyncParallelism(8)
	if got := s.peerInFlightBudget(bs, 0); got != ibdPeerInFlightMax {
		t.Fatalf("near-tip peer budget=%d want %d", got, ibdPeerInFlightMax)
	}
	b, ok := s.claimBatch(bs, 0)
	if !ok {
		t.Fatal("expected near-tip claim")
	}
	if len(b.heights) != ibdGetDataBatch {
		t.Fatalf("claimed %d want %d", len(b.heights), ibdGetDataBatch)
	}
	if b.heights[0] != tip-390 {
		t.Fatalf("first height %d want %d", b.heights[0], tip-390)
	}
}

func TestNearTipStallFloorUsesBodyIBDTimeout(t *testing.T) {
	raw := &progressiveRawState{
		lastTip:              6_381_885,
		contiguousCheckpoint: 6_381_494, // ~391 behind
	}
	raw.mu.Lock()
	defer raw.mu.Unlock()
	if got := raw.stallTimeoutFloorForLocked(raw.lastTip, raw.contiguousCheckpoint); got != blockStallingTimeoutBodyIBDFloor {
		t.Fatalf("near-tip body lag floor=%v want %v", got, blockStallingTimeoutBodyIBDFloor)
	}
	if got := raw.stallTimeoutFloorForLocked(100, 100); got != blockStallingTimeoutDefault {
		t.Fatalf("caught-up floor=%v want %v", got, blockStallingTimeoutDefault)
	}
}

func TestShouldPauseHeaderCatchUpNearTipKeepsGetheaders(t *testing.T) {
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
	const tipH = 534_000
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(int64(tipH) - 391)
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, tipH) {
		t.Fatal("near-tip body lag must keep getheaders for tip follow")
	}
}

func TestClaimBatchAdaptiveDownloadFirstIBD(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 5000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(2000)
	if !shouldSkipDiskBodyProbe(bs) {
		t.Fatal("download-first IBD must skip per-height disk probes")
	}
	var s progressiveRawState
	s.SetSyncParallelism(8)
	b, ok := s.claimBatch(bs, 0)
	if !ok {
		t.Fatal("expected claim")
	}
	// MemeBlocks: each getdata send is 128; the 256 budget fills via refill.
	want := ibdGetDataBatch
	if len(b.heights) != want {
		t.Fatalf("claimed %d want %d (MemeBlocks getdata batch)", len(b.heights), want)
	}
	if b.heights[0] != 2001 {
		t.Fatalf("first height %d want 2001", b.heights[0])
	}
	if b.heights[len(b.heights)-1] != 2000+int64(want) {
		t.Fatalf("last height %d want %d", b.heights[len(b.heights)-1], 2000+int64(want))
	}
}

func TestClaimBatchSkipsStagedHoleAndKeepsFullWindow(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 5000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	bs.SeedContiguousTip(2000)
	h80, err := j.ReadHeaderAt(2001)
	if err != nil {
		t.Fatal(err)
	}
	st := bs.stage()
	st.mu.Lock()
	// Test-only fixture: never drained (no writer loop under go test).
	st.byH[2001] = downloadStageEntry{want: pow.BlockHashLE(h80), payload: []byte{1}, at: time.Now()}
	st.bytes = 1
	st.mu.Unlock()

	var s progressiveRawState
	s.SetSyncParallelism(8)
	b, ok := s.claimBatch(bs, 0)
	if !ok {
		t.Fatal("expected claim of unstaged heights past the RAM-staged hole")
	}
	if !bs.DownloadStageHas(2001) {
		t.Fatal("claimBatch must not drain the staged hole on the getdata path")
	}
	if b.heights[0] != 2002 {
		t.Fatalf("first height %d want 2002 (skip staged 2001)", b.heights[0])
	}
	if len(b.heights) != ibdGetDataBatch {
		t.Fatalf("claimed %d want %d (full getdata window past staged hole)", len(b.heights), ibdGetDataBatch)
	}
}

func TestPeerInFlightBudget(t *testing.T) {
	s := &progressiveRawState{
		syncWorkers: 8,
		laneAddr:    map[int]string{0: "1.2.3.4:22556", 1: "5.6.7.8:22556"},
	}
	nearTip := EffectiveProgressiveBatchSize(8)
	if got := s.peerInFlightBudget(nil, 0); got != nearTip {
		t.Fatalf("near-tip unknown peer budget=%d want %d", got, nearTip)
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
	if got := s.peerInFlightBudget(bs, 1); got != ibdPeerInFlightMax {
		t.Fatalf("body-IBD peer budget=%d want flat %d", got, ibdPeerInFlightMax)
	}
	s.mu.Lock()
	s.lastStallPeer = "1.2.3.4:22556"
	s.lastStallAt = time.Now()
	s.mu.Unlock()
	if got := s.peerInFlightBudget(bs, 0); got != ibdPeerInFlightSlowFloor {
		t.Fatalf("hard-stall peer budget=%d want %d", got, ibdPeerInFlightSlowFloor)
	}
	if got := s.peerInFlightBudget(bs, 1); got != ibdPeerInFlightMax {
		t.Fatalf("other peer should stay flat max, got %d", got)
	}
	s.mu.Lock()
	s.lastStallPeer = ""
	s.ramPressureLevel = 1
	s.mu.Unlock()
	if got := s.peerInFlightBudget(bs, 1); got != ibdPeerInFlightFast {
		t.Fatalf("soft RAM pressure body-IBD budget=%d want %d", got, ibdPeerInFlightFast)
	}
	s.mu.Lock()
	s.ramPressureLevel = 2
	s.mu.Unlock()
	if got := s.peerInFlightBudget(bs, 0); got != ibdPeerInFlightFast {
		t.Fatalf("hard RAM pressure body-IBD budget=%d want %d", got, ibdPeerInFlightFast)
	}
}

func TestShouldUseParallelBatchChunksDefersToSharedWindow(t *testing.T) {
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
	bs.SeedContiguousTip(5000)
	low := int64(5001)
	if !shouldFillContiguousFrontierFirst(bs, low) {
		t.Fatal("expected frontier-first during deep body IBD")
	}
	// Dual-queue: hole still preferred first, but ahead exclusive stripes stay enabled so
	// one stalled height cannot freeze every lane on a shared empty window.
	if !shouldUseParallelBatchChunks(bs, low) {
		t.Fatal("ahead exclusive chunks must stay enabled during deep frontier-first IBD")
	}
}

func TestPeerInFlightBudgetReprobesInitialAfterHardFloor(t *testing.T) {
	s := &progressiveRawState{
		syncWorkers:       8,
		laneAddr:          map[int]string{0: "1.2.3.4:22556"},
		laneBudgetApplied: map[int]int{0: ibdPeerInFlightSlowFloor},
	}
	nearTip := EffectiveProgressiveBatchSize(8)
	if got := s.peerInFlightBudget(nil, 0); got != nearTip {
		t.Fatalf("near-tip stale slow-floor mark must use Core sizing, got %d want %d", got, nearTip)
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
	if got := s.peerInFlightBudget(bs, 0); got != ibdPeerInFlightMax {
		t.Fatalf("body-IBD stale slow-floor mark must jump to flat max, got %d", got)
	}
}

func TestBodyIBDStallDoesNotDisconnectDeliveringPeer(t *testing.T) {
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
	bs.SeedContiguousTip(5000)
	if !ShouldDeferConnectForBodyDownload(bs) {
		t.Fatal("need deep body IBD")
	}
	s := &progressiveRawState{
		syncWorkers:       8,
		inFlight:          map[int64][32]byte{5001: {}, 5100: {}},
		inFlightLane:      map[int64]int{5001: 0, 5100: 0},
		inFlightAt:        map[int64]time.Time{5001: time.Now(), 5100: time.Now()},
		laneAddr:          map[int]string{0: "1.2.3.4:22556"},
		laneDownloadSince: map[int]time.Time{0: time.Now()},
		stallingSince:     time.Now().Add(-30 * time.Second),
		softStallFrontier: -1,
		laneDelivery: map[int][]laneDeliverySample{
			0: {{at: time.Now().Add(-2 * time.Second), n: 40}},
		},
	}
	peer, stalled := s.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if stalled || peer != "" {
		t.Fatalf("body IBD must not stall-disconnect a delivering peer, peer=%q stalled=%v", peer, stalled)
	}
	if len(s.inFlight) != 2 {
		t.Fatalf("ahead inflight must remain, left %v", s.inFlight)
	}
}

func TestBodyIBDStallLeavesActiveBatch(t *testing.T) {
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
	bs.SeedContiguousTip(5000)
	canceled := false
	s := &progressiveRawState{
		syncWorkers:       8,
		inFlight:          map[int64][32]byte{5001: {}},
		inFlightLane:      map[int64]int{5001: 0},
		inFlightAt:        map[int64]time.Time{5001: time.Now()},
		laneAddr:          map[int]string{0: "1.2.3.4:22556"},
		laneDownloadSince: map[int]time.Time{0: time.Now()},
		stallingSince:     time.Now().Add(-30 * time.Second),
		softStallFrontier: -1,
		activeBatch:       map[int]*batchSlot{0: {cancel: func() { canceled = true }}},
		laneDelivery: map[int][]laneDeliverySample{
			0: {{at: time.Now().Add(-2 * time.Second), n: 40}},
		},
	}
	peer, stalled := s.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if stalled || peer != "" {
		t.Fatalf("body IBD must not stall-disconnect, peer=%q stalled=%v", peer, stalled)
	}
	if canceled {
		t.Fatal("body IBD stall path must not cancel a live getdata batch")
	}
	if !s.laneHasActiveBatch(0) {
		t.Fatal("activeBatch must remain so the pipe can refill")
	}
	if len(s.inFlight) != 1 {
		t.Fatalf("inFlight=%v want hole still claimed", s.inFlight)
	}
}

func TestReserveHoleClaimSlotsFreesAheadBudget(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 100
	bs.contiguousMu.Unlock()
	s := &progressiveRawState{
		inFlight:     map[int64][32]byte{},
		inFlightLane: map[int64]int{},
		syncWorkers:  4,
	}
	// Fill lane 0 to budget with ahead-only heights (hole 101 free).
	budget := 16
	for i := 0; i < budget; i++ {
		h := int64(200 + i)
		s.inFlight[h] = [32]byte{byte(i)}
		s.inFlightLane[h] = 0
	}
	s.mu.Lock()
	freed := s.reserveHoleClaimSlotsLocked(bs, 0, 101, budget)
	laneN := s.inFlightCountForLaneLocked(0)
	_, holeBusy := s.inFlight[101]
	s.mu.Unlock()
	if freed < 1 {
		t.Fatalf("freed=%d want ahead trimmed for hole reserve", freed)
	}
	if holeBusy {
		t.Fatal("hole height must remain unclaimed by reserve helper")
	}
	reserve := holeFillBatchSizeValue(false, budget)
	if laneN > budget-reserve {
		t.Fatalf("lane in-flight=%d want <= %d (budget %d reserve %d)", laneN, budget-reserve, budget, reserve)
	}
}

func TestRebalanceAheadForOrphanedHole(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 50
	bs.contiguousMu.Unlock()
	s := &progressiveRawState{
		inFlight:         map[int64][32]byte{60: {}, 61: {}, 62: {}, 400: {}, 401: {}},
		inFlightLane:     map[int64]int{60: 1, 61: 1, 62: 2, 400: 1, 401: 2},
		laneAddr:         map[int]string{1: "1.1.1.1:22556", 2: "2.2.2.2:22556"},
		syncWorkers:      4,
		emptyClaimStreak: 5, // hole-starved: enable tight far-ahead trim
	}
	// Past the 1024-claim ahead window the highest heights are trimmed first.
	for h := int64(2000); h < 2000+1024; h++ {
		s.inFlight[h] = [32]byte{}
		s.inFlightLane[h] = 2
	}
	ch := s.HoleReclaimWaitCh()
	s.mu.Lock()
	freed := s.rebalanceAheadForHoleLocked(bs)
	s.mu.Unlock()
	if freed != 5 {
		t.Fatalf("freed=%d want 5 claims over the ahead window while hole 51 orphaned", freed)
	}
	for _, h := range []int64{60, 61, 62, 400, 401} {
		if _, ok := s.inFlight[h]; !ok {
			t.Fatalf("near ahead %d must remain after orphaned-hole rebalance", h)
		}
	}
	if _, ok := s.inFlight[2000+1023]; ok {
		t.Fatal("highest far-ahead claim must be trimmed first")
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("orphaned-hole rebalance must signal HoleReclaimWaitCh")
	}
}

func TestTrimLaneInFlightToBudget(t *testing.T) {
	s := &progressiveRawState{
		inFlight: map[int64][32]byte{
			100: {}, 101: {}, 102: {}, 103: {}, 200: {},
		},
		inFlightLane: map[int64]int{
			100: 0, 101: 0, 102: 0, 103: 0, 200: 0,
		},
	}
	s.mu.Lock()
	freed := s.trimLaneInFlightToBudgetLocked(0, 2)
	s.mu.Unlock()
	if freed != 3 {
		t.Fatalf("freed=%d want 3", freed)
	}
	if len(s.inFlight) != 2 {
		t.Fatalf("remaining=%d want 2 (lowest heights kept)", len(s.inFlight))
	}
	if _, ok := s.inFlight[100]; !ok {
		t.Fatal("keep lowest height 100")
	}
	if _, ok := s.inFlight[101]; !ok {
		t.Fatal("keep height 101")
	}
}

func TestCoreStallSignalsHoleReclaim(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.contiguousMu.Lock()
	bs.contiguousTip = 10
	bs.contiguousMu.Unlock()
	s := &progressiveRawState{
		inFlight:      map[int64][32]byte{11: {}, 20: {}},
		inFlightLane:  map[int64]int{11: 0, 20: 0},
		laneAddr:      map[int]string{0: "9.9.9.9:22556"},
		stallingSince: time.Now().Add(-3 * time.Second),
	}
	ch := s.HoleReclaimWaitCh()
	peer, stalled := s.maybePenalizeStallingPeer(bs, NewBlockPeerScorer(), nil)
	if !stalled || peer != "9.9.9.9:22556" {
		t.Fatalf("peer=%q stalled=%v", peer, stalled)
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("Core stall must wake HoleReclaimWaitCh for immediate getdata reassign")
	}
}
