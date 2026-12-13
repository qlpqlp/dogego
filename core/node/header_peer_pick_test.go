// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"sort"
	"testing"
	"time"

	"dogego/chain"
	"dogego/wire"
)

func TestHeaderSyncProbeShouldReturnAfterFirstHandshake(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if headerSyncProbeShouldReturn(0, 12, time.Time{}, now, headerSyncPeerProbeFirstGrace, false) {
		t.Fatal("empty probe must keep dialing")
	}
	if !headerSyncProbeShouldReturn(0, 12, time.Time{}, now, headerSyncPeerProbeFirstGrace, true) {
		t.Fatal("exhausted addrs with zero peers must return")
	}
	first := now.Add(-50 * time.Millisecond)
	if headerSyncProbeShouldReturn(1, 12, first, now, headerSyncPeerProbeFirstGrace, false) {
		t.Fatal("below minReady must keep collecting")
	}
	if headerSyncProbeShouldReturn(headerSyncPeerProbeMinReady-1, 12, first, now.Add(headerSyncPeerProbeFirstGrace), headerSyncPeerProbeFirstGrace, false) {
		t.Fatal("below minReady after grace must keep collecting")
	}
	if !headerSyncProbeShouldReturn(headerSyncPeerProbeMinReady, 12, first, now.Add(headerSyncPeerProbeFirstGrace), headerSyncPeerProbeFirstGrace, false) {
		t.Fatal("minReady after grace must start getheaders")
	}
	if !headerSyncProbeShouldReturn(12, 12, first, now, headerSyncPeerProbeFirstGrace, false) {
		t.Fatal("maxProbe reached must return")
	}
}

func TestShouldStartInlineHeaderSyncFromProbeEvenIfCatchUpPending(t *testing.T) {
	if ShouldStartInlineHeaderSyncFromProbe(0, true) {
		t.Fatal("no probed peers cannot start inline getheaders")
	}
	if !ShouldStartInlineHeaderSyncFromProbe(1, true) {
		t.Fatal("first handshaked peer must send getheaders even when catch-up is already pending")
	}
	if !ShouldStartInlineHeaderSyncFromProbe(1, false) {
		t.Fatal("first handshaked peer must send getheaders on a normal start")
	}
}

func TestPickBlockPrimaryPeerPrefersArchival(t *testing.T) {
	probed := []headerSyncPeer{
		{addr: "header", dv: &wire.DecodedVersion{StartHeight: 5_000_000, Services: chain.ServiceNetworkLimited}},
		{addr: "tall-lim", dv: &wire.DecodedVersion{StartHeight: 4_999_000, Services: chain.ServiceNetworkLimited}},
		{addr: "full", dv: &wire.DecodedVersion{StartHeight: 3_000_000, Services: chain.ServiceNetwork}},
	}
	p, ok := pickBlockPrimaryPeer(probed, "header", 0)
	if !ok || p.addr != "full" {
		t.Fatalf("pick=%q ok=%v want full archival for genesis", p.addr, ok)
	}
}

func TestHeaderSyncProbeCandidatesFreshFirst(t *testing.T) {
	s := NewBlockPeerScorer()
	s.NoteBlocksDelivered("old:22556", 100)
	discovered := []string{"seed-a:22556", "seed-b:22556", "seed-c:22556"}
	got := HeaderSyncProbeCandidates(discovered, s, []string{"manual:22556"})
	if len(got) < 4 {
		t.Fatalf("got %v", got)
	}
	if got[0] != "manual:22556" {
		t.Fatalf("expected addnode first, got %v", got[:3])
	}
	// Proven healthy peers from scorer are prioritized right after manual addnodes before unverified DNS
	if got[1] != "old:22556" {
		t.Fatalf("expected proven scorer peer after addnode, got %v", got[:3])
	}
	if got[2] != "seed-a:22556" {
		t.Fatalf("expected fresh DNS after proven, got %v", got[:3])
	}
}

func TestHeaderSyncProbeCandidatesSpreadsIPv4Fresh(t *testing.T) {
	// Same /16 first - spread should interleave the other /16 before remaining same-group addrs.
	discovered := []string{
		"1.2.0.1:22556", "1.2.0.2:22556", "8.8.4.4:22556", "8.8.8.8:22556",
	}
	got := HeaderSyncProbeCandidates(discovered, nil, nil)
	if len(got) < 4 {
		t.Fatalf("got %v", got)
	}
	// First two entries should be one from 1.2/16 and one from 8.8/16 (order of groups follows first seen).
	if got[0] != "1.2.0.1:22556" {
		t.Fatalf("want 1.2.0.1 first, got %v", got[:4])
	}
	if got[1] != "8.8.4.4:22556" {
		t.Fatalf("want 8.8.4.4 second (spread), got %v", got[:4])
	}
}

func TestHeaderSyncPeerSortByStartHeight(t *testing.T) {
	peers := []headerSyncPeer{
		{addr: "a", dv: &wire.DecodedVersion{StartHeight: 100}},
		{addr: "b", dv: &wire.DecodedVersion{StartHeight: 500}},
		{addr: "c", dv: &wire.DecodedVersion{StartHeight: 200}},
	}
	sort.Slice(peers, func(i, j int) bool {
		return peers[i].startHeight() > peers[j].startHeight()
	})
	if peers[0].addr != "b" || peers[1].addr != "c" || peers[2].addr != "a" {
		t.Fatalf("sort order: %s %s %s", peers[0].addr, peers[1].addr, peers[2].addr)
	}
}

func TestCollectSpareHeaderSyncPeers(t *testing.T) {
	h1, h2 := net.Pipe()
	defer h1.Close()
	defer h2.Close()
	p1, p2 := net.Pipe()
	defer p1.Close()
	defer p2.Close()
	e1, e2 := net.Pipe()
	defer e1.Close()
	defer e2.Close()
	probed := []headerSyncPeer{
		{addr: "header", conn: h1},
		{addr: "primary", conn: p1},
		{addr: "extra", conn: e1},
	}
	spare := collectSpareHeaderSyncPeers(probed, "header", "primary", true)
	if len(spare) != 1 || spare[0].addr != "extra" {
		t.Fatalf("dedicated kept: got %v", spareAddrs(spare))
	}
	spare = collectSpareHeaderSyncPeers(probed, "header", "primary", false)
	if len(spare) != 2 {
		t.Fatalf("dedicated unused should keep header+extra, got %v", spareAddrs(spare))
	}
}

func spareAddrs(peers []headerSyncPeer) []string {
	out := make([]string, len(peers))
	for i, p := range peers {
		out[i] = p.addr
	}
	return out
}
