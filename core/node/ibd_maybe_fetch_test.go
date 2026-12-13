// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"sync/atomic"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestShouldRequestHeadersNowForMiningTipFollow(t *testing.T) {
	if !ShouldRequestHeadersNow(0, 0) {
		t.Fatal("unknown peer height must getheaders immediately on start")
	}
	if !ShouldRequestHeadersNow(6_382_242, 6_382_243) {
		t.Fatal("one header behind must getheaders immediately (mining)")
	}
	if ShouldRequestHeadersNow(6_382_242, 6_382_242) {
		t.Fatal("caught peer height does not need a dedicated getheaders burst")
	}
	if !ShouldRequestHeadersNow(534_000, 6_000_000) {
		t.Fatal("deep header lag must getheaders immediately")
	}
}

func TestHeaderFetchUnattendedIsLiveStuckState(t *testing.T) {
	if !HeaderFetchUnattended(true, false, false, false) {
		t.Fatal("pending with no fetcher must be treated as unattended")
	}
	if HeaderFetchUnattended(true, true, false, false) {
		t.Fatal("dedicated header peer is attending")
	}
	if HeaderFetchUnattended(true, false, true, false) {
		t.Fatal("background recovery is attending")
	}
	if HeaderFetchUnattended(true, false, false, true) {
		t.Fatal("body-IBD pause is intentional, not unattended")
	}
	if HeaderFetchUnattended(false, false, false, false) {
		t.Fatal("idle caught-up headers are not unattended")
	}
}

func TestMaybeFetchHeadersThenBodiesInParallel(t *testing.T) {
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
	const tipH = 5_000
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SoftSeedContiguousFromCheckpoint(1_000)
	bs.NotePeerStartHeight(int32(tipH + 80_000))
	if !ShouldRequestHeadersNow(tipH, int32(tipH+80_000)) {
		t.Fatal("must fetch latest headers while bodies catch up")
	}
	if !ShouldRequestBodiesNow(bs) {
		t.Fatal("local headers lead stored bodies; getdata must run while the peer is still 80k headers ahead")
	}
	if ShouldPauseHeaderCatchUpForBodyIBD(bs, int32(tipH+80_000)) {
		t.Fatal("must not pause getheaders while the peer is ahead")
	}
}

func TestMaybeFetchBodiesCaughtStillFollowsNewHeaders(t *testing.T) {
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
	const tipH = 6_000
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	// SoftSeed without tip bodies must not freeze getdata (live SoftSeed=tip remain=0 bug).
	bs.SoftSeedContiguousFromCheckpoint(tipH)
	bs.NoteTrustedContiguousFloor(tipH)
	if !ShouldRequestBodiesNow(bs) {
		t.Fatal("SoftSeed tip without tip body must still request getdata")
	}
	if !ShouldRequestHeadersNow(tipH, int32(tipH+5)) {
		t.Fatal("mining node must still pull new headers immediately")
	}
	// With a real tip body on disk, SoftSeed is honest and getdata can rest.
	writeTestCoverageBodyFile(t, j, rs, tipH)
	bs.SoftSeedContiguousFromCheckpoint(tipH)
	bs.NoteTrustedContiguousFloor(tipH)
	if ShouldRequestBodiesNow(bs) {
		t.Fatal("no getdata when tip body is on disk and SoftSeed matches the header tip")
	}
}

func TestMaybeResumeKicksUnattendedPendingGetheaders(t *testing.T) {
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
	bs.SeedContiguousTip(534_000)
	wasPaused := false
	var pending atomic.Bool
	pending.Store(true)
	var lastKick time.Time
	var force bool
	kicked := false
	ok := MaybeResumeHeaderCatchUpAfterBodyIBD(j, bs, 6_000_000, &wasPaused, &pending, &lastKick, func(f bool) bool {
		kicked = true
		force = f
		return true
	})
	if !ok || !kicked || !force {
		t.Fatalf("unattended pending must force getheaders immediately ok=%v kicked=%v force=%v", ok, kicked, force)
	}
}

func TestSoloMiningWaitsForTipButFetchIsIndependent(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 100)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SoftSeedContiguousFromCheckpoint(40)
	ready, reason := SoloMiningTipReady(SoloMinerOpts{BlockStore: bs})
	if ready {
		t.Fatal("hasher must stay off until bodies and connect reach the tip")
	}
	if reason != soloMiningWaitBodies {
		t.Fatalf("reason=%q want bodies wait", reason)
	}
	if !ShouldRequestBodiesNow(bs) || !ShouldRequestHeadersNow(100, 200) {
		t.Fatal("fetch pipelines must stay live while mining waits for the tip")
	}
}

func TestShouldDeferInvBlockFetchLatestHeaderWhenOneBehind(t *testing.T) {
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
	const tipH = 2_000
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	bs.SoftSeedContiguousFromCheckpoint(tipH - 1)
	h80, err := j.ReadHeaderAt(tipH)
	if err != nil {
		t.Fatal(err)
	}
	tipHash := pow.BlockHashLE(h80)
	if ShouldDeferInvBlockFetch(bs, tipHash) {
		t.Fatal("mining must getdata the latest announced block as soon as it is one height past stored bodies")
	}
	if !ShouldRequestBodiesNow(bs) {
		t.Fatal("one new header must start body download immediately")
	}
}
