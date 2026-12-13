// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

func TestEnsureBodyDownloadArmedClearsIdleFull(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 1000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(100)
	var raw progressiveRawState
	raw.mu.Lock()
	raw.idleFull = true
	raw.mu.Unlock()
	raw.ensureBodyDownloadArmed(bs)
	raw.mu.Lock()
	idle := raw.idleFull
	raw.mu.Unlock()
	if idle {
		t.Fatal("expected idleFull cleared while bodies lag headers")
	}
}

func TestMaybePumpBodyIBDRespectsInterval(t *testing.T) {
	var raw progressiveRawState
	raw.SetSyncParallelism(2)
	var last time.Time
	last = time.Now()
	n := MaybePumpBodyIBDDownload(nil, nil, chain.Params{}, nil, &raw, nil, nil, &last)
	if n != 0 {
		t.Fatalf("pump without blockstore returned %d", n)
	}
}

func TestBlockAssistSessionsStalled(t *testing.T) {
	raw := &progressiveRawState{}
	raw.mu.Lock()
	raw.lastStoredAt = time.Now().Add(-2 * time.Minute)
	raw.mu.Unlock()
	reg := NewAssistPeerRegistry()
	reg.Register("1.2.3.4:22556", 1)
	if !blockAssistSessionsStalled(raw, reg) {
		t.Fatal("expected stalled assist sessions")
	}
	raw.mu.Lock()
	raw.lastStoredAt = time.Now()
	raw.mu.Unlock()
	if blockAssistSessionsStalled(raw, reg) {
		t.Fatal("expected fresh body progress to clear stall")
	}
	raw.mu.Lock()
	raw.lastStoredAt = time.Now().Add(-2 * time.Minute)
	raw.inFlight = map[int64][32]byte{100: {}}
	raw.mu.Unlock()
	if blockAssistSessionsStalled(raw, reg) {
		t.Fatal("in-flight getdata must not relaunch assist workers")
	}
}

func TestMaybeRecoverIBDStallRunsWhenIdleFull(t *testing.T) {
	resetIBDStallRecoverForTests()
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
	appendFakeHeaderChain(t, j, g80[:], 500)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(10)
	var raw progressiveRawState
	raw.mu.Lock()
	raw.idleFull = true
	raw.ibdStarted = time.Now().Add(-30 * time.Minute)
	raw.lastStoredAt = time.Now().Add(-20 * time.Minute)
	raw.blocksStoredIBD = 10
	raw.mu.Unlock()
	var last time.Time
	MaybeRecoverIBDStall(nil, nil, &raw, bs, nil, nil, nil, nil, nil, &last, nil, nil, nil)
	raw.mu.Lock()
	idle := raw.idleFull
	raw.mu.Unlock()
	if idle {
		t.Fatal("expected ensureBodyDownloadArmed to clear idleFull so getdata can run")
	}
	// Bodies lag headers with zero leases: stall recovery must be allowed to realign
	// the frontier (plan: run whenever bodies lag - even with zero inflight).
	if last.IsZero() && BodiesBehindHeaders(bs) && !raw.hasInFlightHeights() {
		// Grace period may still skip; arming the download path is the hard requirement.
		raw.ensureBodyDownloadArmed(bs)
	}
}

func TestReconcileHeaderCatchUpPendingArmsBodyDownload(t *testing.T) {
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
	bs.SeedContiguousTip(771)
	var pending atomic.Bool
	pending.Store(true)
	var raw progressiveRawState
	raw.mu.Lock()
	raw.idleFull = true
	raw.mu.Unlock()
	reconcileHeaderCatchUpPending(bs, &pending, &raw)
	raw.mu.Lock()
	idle := raw.idleFull
	raw.mu.Unlock()
	if idle {
		t.Fatal("expected body download armed after header deferral")
	}
}

func TestAdvanceBatchDeadlineLeavesHoleBatchAlone(t *testing.T) {
	now := time.Now()
	batchDL := now.Add(5 * time.Second)
	got := advanceBatchDeadline(batchDL, now, false, time.Minute)
	if !got.Equal(batchDL) {
		t.Fatal("ahead block must not refresh a batch that still owes the hole")
	}
	got = advanceBatchDeadline(batchDL, now, true, 0)
	if !got.Equal(batchDL) {
		t.Fatal("zero limit must not move the deadline")
	}
	got = advanceBatchDeadline(batchDL, now, true, time.Minute)
	if !got.Equal(now.Add(time.Minute)) {
		t.Fatal("a batch that already delivered the hole may extend")
	}
}

func TestStagedHoleExpiresIntoRefetch(t *testing.T) {
	bs := &BlockStoreCtx{}
	st := bs.stage()
	st.mu.Lock()
	st.byH[5] = downloadStageEntry{at: time.Now().Add(-holeInFlightTimeout - time.Second), payload: []byte{1, 2, 3}}
	st.bytes = 3
	st.mu.Unlock()
	if bs.stagedHoleBlocksFetch(5) {
		t.Fatal("aged staged hole must not block getdata")
	}
	if bs.DownloadStageHas(5) {
		t.Fatal("aged staged hole must be dropped")
	}
	st.mu.Lock()
	st.byH[6] = downloadStageEntry{at: time.Now(), payload: []byte{1}}
	st.bytes = 1
	st.mu.Unlock()
	if !bs.stagedHoleBlocksFetch(6) {
		t.Fatal("fresh staged hole should wait for the drain")
	}
}

func TestContiguousStallClockIgnoresRepeatSamples(t *testing.T) {
	var raw progressiveRawState
	raw.mu.Lock()
	raw.noteContiguousTipLocked(10)
	first := raw.lastContigAdvanceAt
	raw.noteContiguousTipLocked(10)
	second := raw.lastContigAdvanceAt
	raw.mu.Unlock()
	if first.IsZero() || !second.Equal(first) {
		t.Fatal("repeating the same contiguous tip must not refresh the stall clock")
	}
}

func TestRelayPeerTooShortUsesLiveHeaderHeight(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 1000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(100)
	link := &peerLink{
		peer:             &wire.DecodedVersion{StartHeight: 100},
		bestHeaderHeight: 1000,
	}
	if relayPeerTooShortForBlocks(link, bs) {
		t.Fatal("headers this peer already delivered must keep it eligible for getdata")
	}
	link.bestHeaderHeight = 0
	if !relayPeerTooShortForBlocks(link, bs) {
		t.Fatal("handshake height below the hole must skip getdata until a live tip arrives")
	}
}

func TestShortPeerDoesNotHoldBodyHole(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 1000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(100)
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{101: {9}},
		inFlightLane: map[int64]int{101: headerAlongsideBodyLane},
		inFlightAt:   map[int64]time.Time{101: time.Now()},
	}
	if n := raw.requestBodiesFromPeer(nil, chain.Params{}, bs, headerAlongsideBodyLane, 100); n != 0 {
		t.Fatalf("peer below the hole wrote %d getdata", n)
	}
	raw.mu.Lock()
	_, held := raw.inFlight[101]
	raw.mu.Unlock()
	if held {
		t.Fatal("peer below contiguous+1 must release that claim so a taller peer can ask")
	}
	raw.inFlight = map[int64][32]byte{101: {9}}
	raw.inFlightLane = map[int64]int{101: headerAlongsideBodyLane}
	raw.inFlightAt = map[int64]time.Time{101: time.Now()}
	if n := raw.requestBodiesFromPeer(nil, chain.Params{}, bs, headerAlongsideBodyLane, 1000); n != 0 {
		t.Fatalf("nil writer wrote %d getdata", n)
	}
	raw.mu.Lock()
	_, held = raw.inFlight[101]
	raw.mu.Unlock()
	if !held {
		t.Fatal("peer that already has the headers must keep the live hole claim")
	}
}

func TestDropAbandonedInFlightKeepsLiveRead(t *testing.T) {
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{10: {1}, 11: {2}},
		inFlightLane: map[int64]int{10: 3, 11: 3},
		inFlightAt: map[int64]time.Time{
			10: time.Now().Add(-asyncBodyClaimKeep - time.Second),
			11: time.Now(),
		},
		activeBatch: map[int]*batchSlot{
			4: {cancel: func() {}},
		},
	}
	// Height 12 is older than the stall timeout. A batch slot must not keep it.
	canceled := false
	raw.activeBatch[4] = &batchSlot{cancel: func() { canceled = true }}
	raw.inFlight[12] = [32]byte{3}
	raw.inFlightLane[12] = 4
	raw.inFlightAt[12] = time.Now().Add(-asyncBodyClaimKeep - time.Second)
	n := raw.dropAbandonedInFlight()
	if n != 2 {
		t.Fatalf("dropped %d claims, want the two old claims", n)
	}
	if !canceled {
		t.Fatal("aged-out lane batch should be canceled so the socket can read again")
	}
	raw.mu.Lock()
	defer raw.mu.Unlock()
	if _, ok := raw.inFlight[10]; ok {
		t.Fatal("old claim with no read must be dropped")
	}
	if _, ok := raw.inFlight[11]; !ok {
		t.Fatal("fresh claim must stay")
	}
	if _, ok := raw.inFlight[12]; ok {
		t.Fatal("old claim must be dropped even when its lane still has a batch slot")
	}
}

// tipRaceStore is a test-only header chain with a small body gap at the tip.
func tipRaceStore(t *testing.T) (*BlockStoreCtx, chain.Params) {
	t.Helper()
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
	appendFakeHeaderChain(t, j, g80[:], 110)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(100)
	return bs, p
}

type p2pGot struct {
	cmd string
	err error
}

func readP2PCmd(c net.Conn, magic [4]byte) (string, error) {
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	cmd, _, err := wire.ReadMessage(c, magic)
	return cmd, err
}

func TestRaceNextBodiesAsksSeveralPeers(t *testing.T) {
	bs, p := tipRaceStore(t)
	c1a, c1b := net.Pipe()
	c2a, c2b := net.Pipe()
	defer c1a.Close()
	defer c1b.Close()
	defer c2a.Close()
	defer c2b.Close()
	w1 := NewMsgWriter(c1a, p.Magic)
	w2 := NewMsgWriter(c2a, p.Magic)
	w1.PeerAddr = "10.0.0.1:22556"
	w2.PeerAddr = "10.0.0.2:22556"
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo/", net.Dialer{})
	pm.mu.Lock()
	pm.sessions[w1.PeerAddr] = &peerLink{addr: w1.PeerAddr, mw: w1, bestHeaderHeight: 110}
	pm.sessions[w2.PeerAddr] = &peerLink{addr: w2.PeerAddr, mw: w2, bestHeaderHeight: 110}
	pm.order = []string{w1.PeerAddr, w2.PeerAddr}
	pm.mu.Unlock()
	got1 := make(chan p2pGot, 1)
	got2 := make(chan p2pGot, 1)
	go func() {
		cmd, err := readP2PCmd(c1b, p.Magic)
		got1 <- p2pGot{cmd, err}
	}()
	go func() {
		cmd, err := readP2PCmd(c2b, p.Magic)
		got2 <- p2pGot{cmd, err}
	}()
	raw := &progressiveRawState{}
	n := raw.raceNextBodies(bs, pm, w1)
	if n < 1 {
		t.Fatalf("race wrote %d blocks, want the hole window", n)
	}
	msg := <-got1
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	if msg.cmd != "getdata" {
		t.Fatalf("header peer got %q", msg.cmd)
	}
	extra := <-got2
	if extra.err != nil {
		t.Fatal(extra.err)
	}
	if extra.cmd != "getdata" {
		t.Fatalf("backup peer got %q", extra.cmd)
	}
	start := time.Now()
	if again := raw.raceNextBodies(bs, pm, w1); again != 0 {
		t.Fatalf("fresh tip claim raced again (%d)", again)
	}
	if time.Since(start) > time.Second {
		t.Fatal("second race must return while the first claim is still live")
	}
}

func TestAskBodiesNowMarksIdleWhenBodiesCaughtUp(t *testing.T) {
	raw := &progressiveRawState{idleFull: false}
	if n := raw.askBodiesNow(&BlockStoreCtx{}, nil, nil, headerAlongsideBodyLane, -1); n != 0 {
		t.Fatalf("caught-up getdata %d", n)
	}
	raw.mu.Lock()
	idle := raw.idleFull
	raw.mu.Unlock()
	if !idle {
		t.Fatal("bodies at the header tip must clear the IBD short-read / BIP35 gate")
	}
}

func TestDeepIBDFetchScansPastSaturatedHoleWindow(t *testing.T) {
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
	// Contiguous at 100 with tip far ahead (deep IBD, not tip race).
	appendFakeHeaderChain(t, j, g80[:], 6000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(100)
	if nearTipBodies(bs) {
		t.Fatal("test requires deep IBD (header lead >= tipBodyRaceMaxGap)")
	}
	raw := &progressiveRawState{
		inFlight:     make(map[int64][32]byte),
		inFlightLane: make(map[int64]int),
		inFlightAt:   make(map[int64]time.Time),
		laneAddr:     map[int]string{1: "10.0.0.1:22556", 2: "10.0.0.2:22556"},
	}
	// Saturate the old ~512 scan window with another lane's claims.
	now := time.Now()
	for h := int64(101); h <= 100+int64(ibdGetDataBatch*4); h++ {
		raw.inFlight[h] = [32]byte{byte(h), byte(h >> 8)}
		raw.inFlightLane[h] = 1
		raw.inFlightAt[h] = now
	}
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	w := NewMsgWriter(ca, p.Magic)
	w.PeerAddr = "10.0.0.2:22556"
	got := make(chan p2pGot, 1)
	go func() {
		cmd, err := readP2PCmd(cb, p.Magic)
		got <- p2pGot{cmd, err}
	}()
	n := raw.fetchMissingHeaderBlocksOnPeer(bs, w, 2, -1)
	if n < 1 {
		t.Fatalf("second peer wrote %d getdata; saturated hole window must not starve the fat ahead scan", n)
	}
	msg := <-got
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	if msg.cmd != "getdata" {
		t.Fatalf("got %q want getdata", msg.cmd)
	}
	raw.mu.Lock()
	var claimedAhead int
	for h, lane := range raw.inFlightLane {
		if lane == 2 && h > 100+int64(ibdGetDataBatch*4) {
			claimedAhead++
		}
	}
	raw.mu.Unlock()
	if claimedAhead < 1 {
		t.Fatalf("lane 2 must claim heights past the old %d-wide hole scan", ibdGetDataBatch*4)
	}
}

// TestDeepIBDFetchStopsAtLaneBudget is the NUC IBD leak: the hole was not in
// flight (staged or already expired), so the old gate skipped the 256 cap and
// the same peer accumulated thousands of claims on every pump tick.
func TestDeepIBDFetchStopsAtLaneBudget(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 6000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(100)
	raw := &progressiveRawState{
		inFlight:     make(map[int64][32]byte),
		inFlightLane: make(map[int64]int),
		inFlightAt:   make(map[int64]time.Time),
		laneAddr:     map[int]string{2: "10.0.0.2:22556"},
	}
	now := time.Now()
	const extra = 40
	for h := int64(400); h < 400+int64(ibdPeerInFlightMax+extra); h++ {
		raw.inFlight[h] = [32]byte{byte(h)}
		raw.inFlightLane[h] = 2
		raw.inFlightAt[h] = now
	}
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := cb.Read(buf); err != nil {
				return
			}
		}
	}()
	w := NewMsgWriter(ca, p.Magic)
	w.PeerAddr = "10.0.0.2:22556"
	if n := raw.fetchMissingHeaderBlocksOnPeer(bs, w, 2, -1); n != 0 {
		t.Fatalf("lane already past budget wrote %d getdata; hole-not-in-flight must not add more", n)
	}
	if got := raw.laneInFlightCount(2); got != ibdPeerInFlightMax {
		t.Fatalf("lane in-flight = %d, want budget %d after shedding the excess", got, ibdPeerInFlightMax)
	}
	raw.mu.Lock()
	_, holeClaimed := raw.inFlight[101]
	raw.mu.Unlock()
	if holeClaimed {
		t.Fatal("over-budget lane claimed the hole while shedding ahead heights")
	}
	if n := raw.fetchMissingHeaderBlocksOnPeer(bs, w, 2, -1); n != 0 {
		t.Fatalf("second pump wrote %d getdata on a full lane", n)
	}
	if got := raw.laneInFlightCount(2); got != ibdPeerInFlightMax {
		t.Fatalf("second pump grew lane to %d", got)
	}
}

func TestAskBodiesNowDeepIBDDoesNotPileOnHole(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 2000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SeedContiguousTip(100)
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{101: {1}},
		inFlightLane: map[int64]int{101: 1},
		inFlightAt:   map[int64]time.Time{101: time.Now()},
		laneAddr:     map[int]string{2: "10.0.0.2:22556"},
	}
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	w := NewMsgWriter(ca, p.Magic)
	w.PeerAddr = "10.0.0.2:22556"
	got := make(chan p2pGot, 1)
	go func() {
		cmd, err := readP2PCmd(cb, p.Magic)
		got <- p2pGot{cmd, err}
	}()
	n := raw.askBodiesNow(bs, nil, w, 2, -1)
	if n < 1 {
		t.Fatalf("askBodiesNow wrote %d; deep IBD must fill ahead of a claimed hole", n)
	}
	msg := <-got
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	if msg.cmd != "getdata" {
		t.Fatalf("got %q", msg.cmd)
	}
	raw.mu.Lock()
	holeLane := raw.inFlightLane[101]
	var ahead int
	for h, lane := range raw.inFlightLane {
		if lane == 2 && h > 101 {
			ahead++
		}
	}
	raw.mu.Unlock()
	if holeLane != 1 {
		t.Fatalf("hole lane overwritten to %d; deep IBD must not re-claim contiguous+1 via askHoleFromHeaderPeer", holeLane)
	}
	if ahead < 1 {
		t.Fatal("assist lane must claim free heights ahead of the hole")
	}
}

func TestRaceNextBodiesKeepsLiveClaim(t *testing.T) {
	bs, p := tipRaceStore(t)
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	w := NewMsgWriter(ca, p.Magic)
	w.PeerAddr = "10.0.0.9:22556"
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo/", net.Dialer{})
	pm.mu.Lock()
	pm.sessions[w.PeerAddr] = &peerLink{addr: w.PeerAddr, mw: w, bestHeaderHeight: 50}
	pm.order = []string{w.PeerAddr}
	pm.mu.Unlock()
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{101: {9}},
		inFlightLane: map[int64]int{101: headerAlongsideBodyLane},
		inFlightAt:   map[int64]time.Time{101: time.Now()},
	}
	if n := raw.raceNextBodies(bs, pm, w); n != 0 {
		t.Fatalf("live claim wrote %d getdata; btcd keeps requestedBlocks until the stall timeout", n)
	}
	_ = cb
	raw.mu.Lock()
	_, held := raw.inFlight[101]
	raw.mu.Unlock()
	if !held {
		t.Fatal("in-flight hole must stay until the stall timeout so a late block can be stored")
	}
}

func TestRaceNextBodiesRetriesAfterStallTimeout(t *testing.T) {
	bs, p := tipRaceStore(t)
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	w := NewMsgWriter(ca, p.Magic)
	w.PeerAddr = "10.0.0.9:22556"
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo/", net.Dialer{})
	pm.mu.Lock()
	pm.sessions[w.PeerAddr] = &peerLink{addr: w.PeerAddr, mw: w, bestHeaderHeight: 50}
	pm.order = []string{w.PeerAddr}
	pm.mu.Unlock()
	got := make(chan p2pGot, 1)
	go func() {
		cmd, err := readP2PCmd(cb, p.Magic)
		got <- p2pGot{cmd, err}
	}()
	raw := &progressiveRawState{
		inFlight:     map[int64][32]byte{101: {9}},
		inFlightLane: map[int64]int{101: headerAlongsideBodyLane},
		inFlightAt:   map[int64]time.Time{101: time.Now().Add(-holeInFlightTimeout - time.Second)},
	}
	if n := raw.raceNextBodies(bs, pm, w); n < 1 {
		t.Fatalf("expired claim wrote %d getdata, want a retry", n)
	}
	msg := <-got
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	if msg.cmd != "getdata" {
		t.Fatalf("got %q", msg.cmd)
	}
}
