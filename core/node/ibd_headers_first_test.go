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
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

func TestShouldDeferBodyDownloadUntilHeadersCaughtFreshDatadir(t *testing.T) {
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
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	if !ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("fresh genesis-only journal must defer bodies until a network height is known")
	}
	bs.NotePeerStartHeight(6_000_000)
	if !ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("fresh genesis (no header lead) must defer bodies until getheaders extends the tip")
	}
	if !ShouldRequestHeadersNow(0, 6_000_000) {
		t.Fatal("fresh node must send getheaders immediately")
	}
	var raw progressiveRawState
	if raw.bodiesDownloadActive(bs) {
		t.Fatal("body download must stay off while headers trail the network")
	}
}

func TestShouldDeferBodyDownloadUntilHeadersCaughtAtNetworkTip(t *testing.T) {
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
	const n = 600
	appendFakeHeaderChain(t, j, g80[:], n)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	bs.NotePeerStartHeight(int32(tip))
	if ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatalf("headers at network height %d with bodies behind must start block download", tip)
	}
	bs.NotePeerStartHeight(int32(tip + 10_000))
	if ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("local headers already lead stored bodies; getdata must start while the peer still has more headers")
	}
	if !ShouldRequestHeadersNow(tip, int32(tip+10_000)) {
		t.Fatal("peer still ahead must keep getheaders for mining tip-follow")
	}
}

func TestShouldDeferHeaderRecoveryForBodyIBD(t *testing.T) {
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
	const n = 20_000
	appendFakeHeaderChainAfterGenesis(t, j, g80[:], n, uint32(time.Now().Unix()-30))
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	tip, _ := j.TipHeight()
	bs.SoftSeedContiguousFromCheckpoint(tip - deepBodyIBDLagHeights - 1)
	if shouldDeferHeaderRecoveryForBodyIBD(bs) {
		t.Fatalf("unknown peer tip must keep header recovery armed (tip=%d cont=%d)", tip, bs.ContiguousRawHeight())
	}
	bs.NotePeerStartHeight(int32(tip))
	if !shouldDeferHeaderRecoveryForBodyIBD(bs) {
		t.Fatal("deep body IBD with headers at a fresh peer tip must defer recovery dials")
	}
	bs.NotePeerStartHeight(int32(tip + 50_000))
	if shouldDeferHeaderRecoveryForBodyIBD(bs) {
		t.Fatal("headers still far behind a real peer tip must keep recovery")
	}
}

func TestShouldKeepHeaderRecoveryWhenHeaderTipStale(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 20_000)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	tip, _ := j.TipHeight()
	bs.SoftSeedContiguousFromCheckpoint(tip - deepBodyIBDLagHeights - 1)
	bs.NotePeerStartHeight(int32(tip))
	if shouldDeferHeaderRecoveryForBodyIBD(bs) {
		t.Fatal("stale header nTime must keep recovery even when handshake height matches the local tip")
	}
}

func TestShouldDeferBodyDownloadIgnoresInflatedPeerHeight(t *testing.T) {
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
	// Mid-IBD header tip (above plausible floor) so a 13M junk height is rejected.
	const n = 105_000
	appendFakeHeaderChain(t, j, g80[:], n)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	bs.SoftSeedContiguousFromCheckpoint(headerFirstBodyResumeContig + 100)
	bs.NotePeerStartHeight(13_037_893)
	if ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("inflated 13M peer height must not pause an already-running body IBD")
	}
	if plausiblePeerStartHeight(13_037_893, tip) {
		t.Fatalf("13M vs tip %d must be rejected", tip)
	}
	if plausiblePeerStartHeight(13_037_893, 6_380_709) {
		t.Fatal("13M vs 6.38M header tip must be rejected")
	}
	if !plausiblePeerStartHeight(6_380_709, 6_370_000) {
		t.Fatal("nearby peer height must stay plausible")
	}
}

func TestShouldDeferBodyDownloadUnknownPeerKeepsMidIBDBodies(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], headerFirstBodyResumeContig+500)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SoftSeedContiguousFromCheckpoint(headerFirstBodyResumeContig)
	if ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("unknown peer height must not pause an already-running body IBD")
	}
	var raw progressiveRawState
	if !raw.bodiesDownloadActive(bs) {
		t.Fatal("mid-IBD body download must stay armed when peer tip is still unknown")
	}
}

func TestShouldDeferBodyDownloadWhenHeadersLagDespiteContig(t *testing.T) {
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
	const n = 5_000
	appendFakeHeaderChain(t, j, g80[:], n)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	// Core: local header lead is enough to start getdata. The peer can still be far ahead.
	bs.SoftSeedContiguousFromCheckpoint(headerFirstBodyResumeContig + 100)
	bs.NotePeerStartHeight(int32(tip + 100_000))
	if ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatalf("headers tip %d already lead bodies; peer %d must not block getdata", tip, tip+100_000)
	}
	var raw progressiveRawState
	if !raw.bodiesDownloadActive(bs) {
		t.Fatal("body download must run on the header lead while getheaders continues")
	}
	if !ShouldRequestHeadersNow(tip, int32(tip+100_000)) {
		t.Fatal("must keep getheaders while the peer is still ahead")
	}
}

func TestShouldDeferInvBlockFetchUnknownHashAfterHeaderRewind(t *testing.T) {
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
	const headerTip = 2_000
	appendFakeHeaderChain(t, j, g80[:], headerTip)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	// Rewind leftover: SoftSeed claims bodies above the header journal. Clamp stays honest
	// when the tip body exists so headers-first still defers unknown live-tip inv.
	writeTestCoverageBodyFile(t, j, rs, headerTip)
	bs.SoftSeedContiguousFromCheckpoint(headerTip + 40_000)
	bs.NotePeerStartHeight(6_000_000)
	unknown := [32]byte{0x57, 0xab, 0xc7, 0x01}
	if !ShouldDeferInvBlockFetch(bs, unknown) {
		t.Fatal("unknown block inv must not getdata after a header rewind (headers-first)")
	}
	entries := []wire.InvEntry{{Type: wire.InvTypeBlock, Hash: unknown}}
	if invBlockFetchWorthwhile(bs, entries) {
		t.Fatal("unknown live-tip inv must not be worthwhile until the header is on disk")
	}
	if !ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("headers far behind the network must keep body getdata off")
	}
	if err := fetchAndStoreRawBlockInv(context.Background(), nil, p, unknown, bs, wire.InvTypeBlock, 8, time.Second, -1); err != nil {
		t.Fatalf("unknown-hash getdata must no-op, got %v", err)
	}
}
