// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"testing"
	"time"
)

func TestDisconnectPeerNotFound(t *testing.T) {
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 8}, mustTestnetParams(t), "/DogeGo/", net.Dialer{})
	pm.mu.Lock()
	pm.sessions["10.0.0.1:22556"] = &peerLink{addr: "10.0.0.1:22556"}
	pm.mu.Unlock()
	err := pm.DisconnectPeer("10.0.0.99:22556")
	if err == nil || err.Error() != "Node not found in connected nodes" {
		t.Fatalf("err %v", err)
	}
}

func TestFailPeerLinkClosesPrimary(t *testing.T) {
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 8}, mustTestnetParams(t), "/DogeGo/", net.Dialer{})
	client, server := net.Pipe()
	defer server.Close()
	pm.mu.Lock()
	pm.primary = "203.0.113.5:22556"
	pm.sessions["203.0.113.5:22556"] = &peerLink{addr: "203.0.113.5:22556", conn: client, primary: true}
	pm.mu.Unlock()
	pm.FailPeerLink("203.0.113.5:22556")
	if err := pm.DisconnectPeer("203.0.113.5:22556"); err == nil || err.Error() != "cannot disconnect the primary sync peer" {
		t.Fatalf("primary must stay owned by the sync loop, err %v", err)
	}
	_ = server.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	_, err := server.Read(buf)
	if err == nil {
		t.Fatal("primary conn should be closed")
	}
}

func TestDisconnectPeerHostMatch(t *testing.T) {
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 8}, mustTestnetParams(t), "/DogeGo/", net.Dialer{})
	pm.mu.Lock()
	pm.sessions["127.0.0.1:22556"] = &peerLink{addr: "127.0.0.1:22556"}
	pm.mu.Unlock()
	if err := pm.DisconnectPeer("127.0.0.1:22556"); err != nil {
		t.Fatal(err)
	}
	if pm.HasSession("127.0.0.1:22556") {
		t.Fatal("still connected")
	}
}
