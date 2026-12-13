// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"net"
	"testing"

	"dogego/rpc"
)

func TestPenalizeBlockPeerDisconnectsWithoutBan(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 8, MaxInbound: 4}, mustTestnetParams(t), "/DogeGo/", net.Dialer{})
	addr := "203.0.113.50:22556"
	pm.mu.Lock()
	pm.sessions[addr] = &peerLink{addr: addr, inbound: false}
	pm.mu.Unlock()
	SetPeerDownloadBanHooks(ban, pm)
	t.Cleanup(func() { SetPeerDownloadBanHooks(nil, nil) })

	penalizeBlockPeer(NewBlockPeerScorer(), nil, addr, true)

	ip := net.ParseIP("203.0.113.50")
	if ban.IsBanned(ip) {
		t.Fatal("stall/timeout must not 24h-ban a peer")
	}
	if pm.HasSession(addr) {
		t.Fatal("peer must be disconnected after hard download failure")
	}
}

func TestPenalizeWrongMagicDoesNotBanManager(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	SetPeerDownloadBanHooks(ban, nil)
	t.Cleanup(func() { SetPeerDownloadBanHooks(nil, nil) })

	addr := "198.51.100.9:22556"
	scorer := NewBlockPeerScorer()
	penalizeWrongNetworkPeer(scorer, nil, addr, errors.New("bad magic a0860100, expected c0c0c0c0"))
	if ban.IsBanned(net.ParseIP("198.51.100.9")) {
		t.Fatal("mid-session bad magic must not BanManager-ban (poisoned DNS seeds)")
	}
	st, ok := scorer.Stats(addr)
	if !ok || !st.InCooldown {
		t.Fatalf("expected scorer cooldown, stats %#v ok=%v", st, ok)
	}
}

func TestDialableOrderSkipsBanned(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	SetPeerDownloadBanHooks(ban, nil)
	t.Cleanup(func() { SetPeerDownloadBanHooks(nil, nil) })
	_ = ban.SetBan("203.0.113.77", "add", banBlockDownloadSec, false)

	scorer := NewBlockPeerScorer()
	addrs := []string{"203.0.113.77:22556", "203.0.113.88:22556"}
	ordered := scorer.DialableOrder(addrs, "")
	if len(ordered) != 1 || ordered[0] != "203.0.113.88:22556" {
		t.Fatalf("ordered %#v", ordered)
	}
	if !assistAddrInCooldown(scorer, "203.0.113.77:22556") {
		t.Fatal("banned addr must be skipped by assist")
	}
}

func TestDisconnectPeerForBanIncludesPrimary(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, mustTestnetParams(t), "/DogeGo/", net.Dialer{})
	primary := "203.0.113.10:22556"
	pm.mu.Lock()
	pm.primary = primary
	pm.sessions[primary] = &peerLink{addr: primary, primary: true}
	pm.mu.Unlock()
	SetPeerDownloadBanHooks(ban, pm)
	t.Cleanup(func() { SetPeerDownloadBanHooks(nil, nil) })

	penalizeBlockPeer(nil, nil, primary, true)
	if pm.HasSession(primary) {
		t.Fatal("primary must disconnect on hard download failure")
	}
	pm.mu.Lock()
	p := pm.primary
	pm.mu.Unlock()
	if p != "" {
		t.Fatalf("primary field still %q", p)
	}
	if ban.IsBanned(net.ParseIP("203.0.113.10")) {
		t.Fatal("hard stall/timeout must not BanManager-ban")
	}
}

func TestSoftPenalizeDoesNotBan(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	SetPeerDownloadBanHooks(ban, nil)
	t.Cleanup(func() { SetPeerDownloadBanHooks(nil, nil) })
	penalizeBlockPeer(NewBlockPeerScorer(), nil, "203.0.113.11:22556", false)
	if ban.IsBanned(net.ParseIP("203.0.113.11")) {
		t.Fatal("soft failure must not setban")
	}
}

func TestAssistAddrBannedWithoutScorer(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	SetPeerDownloadBanHooks(ban, nil)
	t.Cleanup(func() { SetPeerDownloadBanHooks(nil, nil) })
	_ = ban.SetBan("1.2.3.4", "add", 3600, false)
	if !assistAddrInCooldown(nil, "1.2.3.4:22556") {
		t.Fatal("banned without scorer")
	}
}
