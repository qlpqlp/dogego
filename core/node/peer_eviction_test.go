// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"testing"
	"time"

	"dogego/chain"
)

func TestEvictStaleRelayPeers(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo/", net.Dialer{})
	pm.RegisterPrimary("primary:1", nil, nil, nil, nil)
	pm.mu.Lock()
	pm.sessions["stale:1"] = &peerLink{
		addr: "stale:1", since: time.Now().Add(-1 * time.Hour),
		lastRecv: time.Now().Add(-2 * relayPeerMaxIdle),
	}
	pm.sessions["fresh:1"] = &peerLink{
		addr: "fresh:1", since: time.Now().Add(-10 * time.Minute),
		lastRecv: time.Now(),
	}
	pm.mu.Unlock()
	n := pm.EvictStaleRelayPeers()
	if n != 1 {
		t.Fatalf("evicted %d want 1", n)
	}
	pm.mu.Lock()
	_, staleOk := pm.sessions["stale:1"]
	_, freshOk := pm.sessions["fresh:1"]
	pm.mu.Unlock()
	if staleOk {
		t.Fatal("stale peer should be removed")
	}
	if !freshOk {
		t.Fatal("fresh peer should remain")
	}
}

func TestDisconnectSilentRelaysAfterResume(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo/", net.Dialer{})
	pm.RegisterPrimary("primary:1", nil, nil, nil, nil)
	pm.mu.Lock()
	pm.sessions["silent:1"] = &peerLink{
		addr: "silent:1", since: time.Now().Add(-1 * time.Hour),
		lastRecv: time.Now().Add(-8 * time.Hour),
	}
	pm.sessions["live:1"] = &peerLink{
		addr: "live:1", since: time.Now().Add(-time.Minute),
		lastRecv: time.Now(),
	}
	pm.mu.Unlock()
	n := pm.DisconnectSilentRelays(2 * time.Second)
	if n != 1 {
		t.Fatalf("dropped %d want 1", n)
	}
	pm.mu.Lock()
	_, silentOk := pm.sessions["silent:1"]
	_, liveOk := pm.sessions["live:1"]
	pm.mu.Unlock()
	if silentOk {
		t.Fatal("silent peer should be dropped after resume")
	}
	if !liveOk {
		t.Fatal("live peer should remain")
	}
}

// Test-only sessions: after hibernate an inbound socket that has not received a
// byte since before the jump is dead too and must leave the mesh with the relays.
func TestDisconnectSilentPeersAfterResumeIncludesInbound(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo/", net.Dialer{})
	pm.RegisterPrimary("primary:1", nil, nil, nil, nil)
	pm.mu.Lock()
	pm.sessions["silent-in:1"] = &peerLink{
		addr: "silent-in:1", inbound: true, since: time.Now().Add(-3 * time.Hour),
		lastRecv: time.Now().Add(-8 * time.Hour),
	}
	pm.sessions["silent-out:1"] = &peerLink{
		addr: "silent-out:1", since: time.Now().Add(-3 * time.Hour),
		lastRecv: time.Now().Add(-8 * time.Hour),
	}
	pm.sessions["live-in:1"] = &peerLink{
		addr: "live-in:1", inbound: true, since: time.Now().Add(-time.Minute),
		lastRecv: time.Now(),
	}
	pm.mu.Unlock()
	if n := pm.DisconnectSilentRelays(2 * time.Second); n != 1 {
		t.Fatalf("relay-only pass dropped %d want 1 (inbound must be kept)", n)
	}
	pm.mu.Lock()
	_, inOk := pm.sessions["silent-in:1"]
	pm.mu.Unlock()
	if !inOk {
		t.Fatal("DisconnectSilentRelays must not touch inbound sessions")
	}
	if n := pm.DisconnectSilentPeersAfterResume(2 * time.Second); n != 1 {
		t.Fatalf("resume pass dropped %d want 1 (silent inbound)", n)
	}
	pm.mu.Lock()
	_, inOk = pm.sessions["silent-in:1"]
	_, liveOk := pm.sessions["live-in:1"]
	pm.mu.Unlock()
	if inOk {
		t.Fatal("silent inbound peer should be dropped after resume")
	}
	if !liveOk {
		t.Fatal("live inbound peer should remain")
	}
}
