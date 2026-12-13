// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

func TestEncodeGetHeadersTipContinuationSingleHash(t *testing.T) {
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
	tipHash, err := j.LastTipHash()
	if err != nil {
		t.Fatal(err)
	}
	pl, err := encodeGetHeadersTipContinuation(j, p)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := wire.DecodeGetHeaders(pl)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Version != p.ProtocolVersion {
		t.Fatalf("ver=%d", msg.Version)
	}
	if len(msg.Locator) != 1 || msg.Locator[0] != tipHash {
		t.Fatalf("locator len=%d want single tip", len(msg.Locator))
	}
	var z [32]byte
	if msg.HashStop != z {
		t.Fatalf("hashStop must be zero for btcd-style continuation")
	}
	_, req, err := encodeGetHeadersTipContinuationRequest(j, p)
	if err != nil {
		t.Fatal(err)
	}
	if req.AnchorHeight != 0 || req.AnchorHash != tipHash || req.LocatorHeight[tipHash] != 0 {
		t.Fatalf("bad request context: %#v", req)
	}

	next := append([]byte(nil), g80[:]...)
	copy(next[4:36], tipHash[:])
	next[76] ^= 1
	if err := j.AppendWireHeaderBatch(next); err != nil {
		t.Fatal(err)
	}
	if !headerRequestAnchorMoved(j, req) {
		t.Fatal("reply anchored before another writer advanced must be classified as stale")
	}
}

func TestDeepHeaderSyncOwnerSingleFlight(t *testing.T) {
	release, err := acquireDeepHeaderSyncOwner("peer-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireDeepHeaderSyncOwner("peer-b"); err != ErrDeepHeaderSyncOwned {
		t.Fatalf("second owner err=%v", err)
	}
	release()
	release2, err := acquireDeepHeaderSyncOwner("peer-b")
	if err != nil {
		t.Fatal(err)
	}
	release2()
}

func TestAddrsForHeaderChasePrefersAhead(t *testing.T) {
	pm := &PeerMgr{
		sessions: map[string]*peerLink{},
		order:    []string{"short:1", "ahead:1", "primary:1"},
	}
	pm.sessions["short:1"] = &peerLink{addr: "short:1", mw: &MsgWriter{}, peer: &wire.DecodedVersion{StartHeight: 100}}
	pm.sessions["ahead:1"] = &peerLink{addr: "ahead:1", mw: &MsgWriter{}, peer: &wire.DecodedVersion{StartHeight: 500}}
	pm.sessions["primary:1"] = &peerLink{addr: "primary:1", mw: &MsgWriter{}, primary: true, peer: &wire.DecodedVersion{StartHeight: 400}}
	got := pm.addrsForHeaderChase(200, 8)
	if len(got) != 2 || got[0] != "ahead:1" || got[1] != "primary:1" {
		t.Fatalf("got %v want ahead then primary (skip short)", got)
	}
}

func TestAddrsForHeaderChaseSkipsShortPeersWhenNetworkAhead(t *testing.T) {
	prev := advertisedHeightSink.Swap(nil)
	t.Cleanup(func() { advertisedHeightSink.Store(prev) })
	bs := &BlockStoreCtx{}
	bs.NotePeerStartHeight(6418851)
	SetAdvertisedHeightSink(bs)
	pm := &PeerMgr{
		sessions: map[string]*peerLink{},
		order:    []string{"short-a:1", "short-b:1"},
	}
	pm.sessions["short-a:1"] = &peerLink{addr: "short-a:1", mw: &MsgWriter{}, peer: &wire.DecodedVersion{StartHeight: 6417808}}
	pm.sessions["short-b:1"] = &peerLink{addr: "short-b:1", mw: &MsgWriter{}, peer: &wire.DecodedVersion{StartHeight: 6418727}}
	got := pm.addrsForHeaderChase(6418808, 8)
	if len(got) != 0 {
		t.Fatalf("got %v want empty so recovery dials peers that are actually ahead", got)
	}
}

// Test-only: with more relays than the poll limit, successive polls rotate so
// every peer is eventually asked instead of the same leading subset.
func TestAddrsForHeaderChaseRotates(t *testing.T) {
	pm := &PeerMgr{sessions: map[string]*peerLink{}}
	for _, a := range []string{"a:1", "b:1", "c:1", "d:1", "e:1"} {
		pm.order = append(pm.order, a)
		pm.sessions[a] = &peerLink{addr: a, mw: &MsgWriter{}, peer: &wire.DecodedVersion{StartHeight: 100}}
	}
	seen := map[string]int{}
	for i := 0; i < 5; i++ {
		got := pm.addrsForHeaderChase(200, 2)
		if len(got) != 2 {
			t.Fatalf("round %d: got %v want 2 addrs", i, got)
		}
		for _, a := range got {
			seen[a]++
		}
	}
	if len(seen) != 5 {
		t.Fatalf("rotation covered %d/5 peers: %v", len(seen), seen)
	}
	if got := rotateHeaderChaseAddrs([]string{"x", "y", "z"}, 2, 2); got[0] != "z" || got[1] != "x" {
		t.Fatalf("rotate wrap got %v", got)
	}
}
