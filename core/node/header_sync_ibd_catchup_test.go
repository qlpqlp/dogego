// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

func TestShouldContinueHeaderCatchUpAt2000VsMainnetPeer(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(t.TempDir()+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	clearUnknownAnnouncedHash()
	// Fresh nTime so HeaderTipStaleNow is false; catch-up is peer-lead only.
	appendFakeHeaderChainAfterGenesis(t, j, gen[:80], 2000, uint32(time.Now().Unix()-30))

	if !shouldContinueHeaderCatchUpDuringIBD(j, 6_221_339) {
		t.Fatal("tip 2000 must continue catch-up when a mainnet peer reports millions of headers")
	}
	if shouldContinueHeaderCatchUpDuringIBD(j, 2000) {
		t.Fatal("fresh tip 2000 should not continue when peer height is also 2000")
	}
	if !headersBehindPeerTip(j, 2001) {
		t.Fatal("any peer lead must count as tip-follow behind")
	}
	if headersBehindPeerTip(j, 2000) {
		t.Fatal("equal tip is not behind")
	}
	if !shouldContinueHeaderCatchUpDuringIBD(j, 2001) {
		t.Fatal("any peer lead must keep dedicated getheaders for mining tip-follow")
	}
	if !headersBehindPeerTip(j, 2800) {
		t.Fatal("800 headers of lag must still tip-follow")
	}
}

func TestShouldContinueHeaderCatchUpUnknownInv(t *testing.T) {
	clearUnknownAnnouncedHash()
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(t.TempDir()+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChainAfterGenesis(t, j, gen[:80], 2000, uint32(time.Now().Unix()-30))
	if shouldContinueHeaderCatchUpDuringIBD(j, 2000) {
		t.Fatal("fresh matching handshake without inv is caught up")
	}
	noteUnknownAnnouncedHash([32]byte{0x22})
	defer clearUnknownAnnouncedHash()
	if !shouldContinueHeaderCatchUpDuringIBD(j, 2000) {
		t.Fatal("unknown block inv must keep catch-up while handshake height still matches")
	}
}

func TestPeerEmptyHeadersNotCaughtWhenTwentySixBehind(t *testing.T) {
	// Live: Dogecoin Core 6382402 vs DogeGo 6382376 (26-block lead, inside the old tip+32 latch).
	const localTip int64 = 6382376
	const peerStart int32 = 6382402
	if peerEmptyHeadersCaughtUp(localTip, peerStart) {
		t.Fatal("empty getheaders must not mean caught up while Core is still ahead")
	}
	if !peerEmptyHeadersCaughtUp(localTip, 6382376) {
		t.Fatal("equal advertised height is caught")
	}
	if !peerEmptyHeadersCaughtUp(localTip, int32(localTip+1)) {
		t.Fatal("one-height handshake/inv snapshot is the next block, not a failed getheaders")
	}
	if !peerEmptyHeadersCaughtUp(localTip, 0) {
		t.Fatal("unknown peer height: this peer's empty reply is caught")
	}
	if LivePeerReadIdle(false) != headerTipFollowReadIdle {
		t.Fatal("quiet relay must not sleep 90s between tip-follow polls")
	}
	if LivePeerReadIdle(true) != headerTipFollowReadIdle {
		t.Fatal("body download must not sleep seconds between header and getdata polls")
	}
}

func TestLiveHeaderFanDialDue(t *testing.T) {
	now := time.Now()
	if liveHeaderFanDialDue(10, 10, time.Time{}, now) {
		t.Fatal("first fan must wait for the reply")
	}
	if liveHeaderFanDialDue(10, 11, now.Add(-2*time.Second), now) {
		t.Fatal("a moving tip must stay on the live mesh")
	}
	if liveHeaderFanDialDue(10, 10, now.Add(-200*time.Millisecond), now) {
		t.Fatal("a fresh fan must not dial before the reply window")
	}
	if !liveHeaderFanDialDue(10, 10, now.Add(-2*time.Second), now) {
		t.Fatal("a stuck tip must dial after the live mesh has had time to answer")
	}
}

func TestLiveHeaderFanShouldDialKeepsReplyWindow(t *testing.T) {
	liveHeaderFanTip.Store(100)
	liveHeaderFanAtUnixNano.Store(time.Now().Add(-1400 * time.Millisecond).UnixNano())
	if liveHeaderFanShouldDial(100) {
		t.Fatal("1.4s is inside the reply window")
	}
	stored := time.Unix(0, liveHeaderFanAtUnixNano.Load())
	if time.Since(stored) < time.Second {
		t.Fatal("a not-yet-due poll restarted the reply window")
	}
	liveHeaderFanAtUnixNano.Store(time.Now().Add(-2 * time.Second).UnixNano())
	if !liveHeaderFanShouldDial(100) {
		t.Fatal("a stuck tip must start a dedicated header download")
	}
	if liveHeaderFanShouldDial(100) {
		t.Fatal("the dial must arm a fresh reply window")
	}
}

func TestHeaderRecoveryIdleAtLiveTip(t *testing.T) {
	if headerRecoveryIdleAtLiveTip(nil, nil) {
		t.Fatal("nil journal is not idle")
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(t.TempDir()+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChainAfterGenesis(t, j, gen[:80], 8, uint32(time.Now().Unix()-20))
	if !headerRecoveryIdleAtLiveTip(j, nil) {
		t.Fatal("fresh header nTime must stop recovery redials")
	}
	if !releaseHeaderCatchUpWhenLive(j, nil, 0, time.Now().Unix()) {
		t.Fatal("fresh tip with no peer ahead must release the catch-up latch")
	}
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	if releaseHeaderCatchUpWhenLive(j, nil, int32(tip+5), time.Now().Unix()) {
		t.Fatal("peer lead must keep the catch-up latch")
	}
	oldDir := t.TempDir()
	jOld, err := store.OpenHeaderJournal(oldDir+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChainAfterGenesis(t, jOld, gen[:80], 8, uint32(time.Now().Unix()-45*60))
	if releaseHeaderCatchUpWhenLive(jOld, nil, 0, time.Now().Unix()) {
		t.Fatal("stale header nTime must keep chasing")
	}
	bs := &BlockStoreCtx{}
	bs.NotePeerStartHeight(int32(tip + 10))
	prev := advertisedHeightSink.Swap(bs)
	t.Cleanup(func() { advertisedHeightSink.Store(prev) })
	if headerRecoveryIdleAtLiveTip(j, nil) {
		t.Fatal("peers ahead must keep header recovery running")
	}
}

func TestShouldForceHeaderRecoveryRestartWaitsForClock(t *testing.T) {
	now := time.Now()
	if shouldForceHeaderRecoveryRestart(5, time.Time{}, now) {
		t.Fatal("zero lastForce must not cancel live header probes")
	}
	if shouldForceHeaderRecoveryRestart(1, now.Add(-3*time.Minute), now) {
		t.Fatal("need at least two suppressed kicks")
	}
	if shouldForceHeaderRecoveryRestart(2, now.Add(-30*time.Second), now) {
		t.Fatal("must wait 2 minutes before force-restart")
	}
	if !shouldForceHeaderRecoveryRestart(2, now.Add(-3*time.Minute), now) {
		t.Fatal("stuck recovery after 2 minutes should force-restart")
	}
}

func TestShouldForceRestartWedgedHeaderRecovery(t *testing.T) {
	if shouldForceRestartWedgedHeaderRecovery(true, true, true) {
		t.Fatal("live recovery with recent header progress must not be cancelled")
	}
	if shouldForceRestartWedgedHeaderRecovery(false, true, false) {
		t.Fatal("non-force kick must not interrupt a silent recovery pass")
	}
	if shouldForceRestartWedgedHeaderRecovery(true, false, false) {
		t.Fatal("nothing already running: start, do not force-restart")
	}
	if !shouldForceRestartWedgedHeaderRecovery(true, true, false) {
		t.Fatal("watchdog/sleep force kick with no recent appends must restart wedged recovery")
	}
}

func TestHeaderSyncShouldContinueAfterProgress(t *testing.T) {
	if headerSyncShouldContinueAfterProgress(nil) {
		t.Fatal("nil")
	}
	if headerSyncShouldContinueAfterProgress(context.Canceled) {
		t.Fatal("force-cancel must stop the candidate loop")
	}
	if !headerSyncShouldContinueAfterProgress(context.DeadlineExceeded) {
		t.Fatal("deadline with tip progress should continue same peer")
	}
	if !headerSyncShouldContinueAfterProgress(fmt.Errorf("timeout waiting for headers")) {
		t.Fatal("timeout string with tip progress should continue")
	}
	if headerSyncShouldContinueAfterProgress(fmt.Errorf("bad nBits at height 1")) {
		t.Fatal("validation errors should not keep the same peer solely due to prior progress")
	}
}

func TestReadDeadlineCapsBusyWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	d := readDeadline(ctx, 5*time.Second)
	if remaining := time.Until(d); remaining > 6*time.Second || remaining < time.Second {
		t.Fatalf("busy-wait deadline should be ~5s, got %v", remaining)
	}
	short, cancelShort := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShort()
	d2 := readDeadline(short, 5*time.Second)
	if remaining := time.Until(d2); remaining > 3*time.Second {
		t.Fatalf("ctx deadline must win when sooner, got %v", remaining)
	}
}

func TestHeadersBehindPeerTipNearExplorerLag(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(t.TempDir()+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, gen[:80], 1000)
	// Tens of headers behind peers must still tip-follow (not only tip+33 dedicated catch-up).
	for _, peerH := range []int32{1001, 1010, 1032, 1033} {
		if !headersBehindPeerTip(j, peerH) {
			t.Fatalf("peer %d must count as behind local tip 1000", peerH)
		}
	}
	if headersBehindPeerTip(j, 1000) {
		t.Fatal("equal tip is caught up")
	}
	if !shouldContinueHeaderCatchUpDuringIBD(j, 1032) {
		t.Fatal("stale header nTime must keep catch-up even for a small peer lead")
	}
}

func TestShouldContinueHeaderCatchUpUnknownPeerHeight(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(t.TempDir()+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, gen[:80], 534_000)
	if !shouldContinueHeaderCatchUpDuringIBD(j, 0) {
		t.Fatal("stale header nTime must keep catch-up even before any peer height is known")
	}
}

func TestShouldContinueHeaderCatchUpStaleNTimeMatchingPeer(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(t.TempDir()+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, gen[:80], 2000)
	clearUnknownAnnouncedHash()
	if !HeaderTipStaleNow(j) {
		t.Fatal("fixture nTime must be stale versus wall clock")
	}
	if !shouldContinueHeaderCatchUpDuringIBD(j, 2000) {
		t.Fatal("mid-IBD stale tip with matching peer height must keep catch-up (plateau freeze)")
	}
}

func TestContinueHeaderCatchUpPastAssumeValidStaleMatchingPeer(t *testing.T) {
	const tip = headerIBDShortStallThrough + 500_000
	if !continueHeaderCatchUp(tip, int32(tip), true) {
		t.Fatal("stale nTime past assumevalid must keep getheaders when handshake height matches")
	}
	if continueHeaderCatchUp(tip, int32(tip), false) {
		t.Fatal("fresh nTime and matching handshake must not start dedicated IBD")
	}
	if !continueHeaderCatchUp(tip, int32(tip+1), false) {
		t.Fatal("any peer lead must keep catch-up")
	}
}

func TestShouldContinueHeaderCatchUpNearTipStaleMatchingPeerIsTipFollow(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(t.TempDir()+"/headers.bin", gen[:])
	if err != nil {
		t.Fatal(err)
	}
	const tip = headerIBDShortStallThrough + 500
	// Fresh nTime so HeaderTipStaleNow is false - near tip with matching peer is caught up.
	appendFakeHeaderChainAfterGenesis(t, j, gen[:80], tip, uint32(time.Now().Unix()-30))
	clearUnknownAnnouncedHash()
	if HeaderTipStaleNow(j) {
		t.Fatal("fixture must have fresh tip nTime")
	}
	if shouldContinueHeaderCatchUpDuringIBD(j, int32(tip)) {
		t.Fatal("near tip with matching peer and fresh nTime must not start dedicated IBD")
	}
}

func TestNetworkPeerStartHeight(t *testing.T) {
	h := NetworkPeerStartHeight(&wire.DecodedVersion{StartHeight: 2000}, nil)
	if h != 2000 {
		t.Fatalf("got %d want 2000", h)
	}
	pm := &PeerMgr{sessions: map[string]*peerLink{
		"a": {peer: &wire.DecodedVersion{StartHeight: 6_000_000}},
	}}
	h = NetworkPeerStartHeight(&wire.DecodedVersion{StartHeight: 2000}, pm)
	if h != 6_000_000 {
		t.Fatalf("got %d want max across peers", h)
	}
}

func TestNetworkPeerStartHeightDropsInflatedOutlier(t *testing.T) {
	pm := &PeerMgr{sessions: map[string]*peerLink{
		"a": {peer: &wire.DecodedVersion{StartHeight: 6_380_709}},
		"b": {peer: &wire.DecodedVersion{StartHeight: 6_380_698}},
		"c": {peer: &wire.DecodedVersion{StartHeight: 13_037_893}},
	}}
	h := NetworkPeerStartHeight(nil, pm)
	if h != 6_380_709 {
		t.Fatalf("got %d want cluster max 6380709", h)
	}
}

func TestBestAdvertisedPeerHeightPrefersStoreWhenHandshakeStale(t *testing.T) {
	bs := &BlockStoreCtx{}
	bs.NotePeerStartHeight(6_382_300)
	h := BestAdvertisedPeerHeight(&wire.DecodedVersion{StartHeight: 6_382_242}, nil, bs)
	if h != 6_382_300 {
		t.Fatalf("got %d want store advertised 6382300 (handshake is a snapshot)", h)
	}
	if BestAdvertisedPeerHeight(&wire.DecodedVersion{StartHeight: 2000}, nil, nil) != 2000 {
		t.Fatal("nil store must keep handshake height")
	}
}
