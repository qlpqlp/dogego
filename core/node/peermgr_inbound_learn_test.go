// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"strconv"
	"testing"

	"dogego/wire"
)

func TestNoteInboundPeerLearnedRoutable(t *testing.T) {
	params := mustTestnetParams(t)
	pm := NewPeerMgr(P2PModeSettings{MaxInbound: 4}, params, "/DogeGo/", net.Dialer{})
	pm.addrs = NewAddrBook()
	// Inbound source port is ephemeral; the peer is learned at the network listen port.
	pm.noteInboundPeerLearned("93.184.216.60:51234", &wire.DecodedVersion{Services: 1})
	addr := net.JoinHostPort("93.184.216.60", strconv.Itoa(params.Port))
	pm.mu.Lock()
	rec := pm.addrs.by[addr]
	n := len(pm.addrs.by)
	pm.mu.Unlock()
	if rec == nil || n != 1 {
		t.Fatalf("expected one addrbook entry at %s, got %d", addr, n)
	}
	if rec.Tried {
		t.Fatal("inbound should not mark tried")
	}
	if rec.Services != 1 {
		t.Fatalf("services %d", rec.Services)
	}
	pm.noteInboundPeerLearned("93.184.216.61:51235", &wire.DecodedVersion{Services: 0})
	pm.mu.Lock()
	n = len(pm.addrs.by)
	pm.mu.Unlock()
	if n != 1 {
		t.Fatal("non NODE_NETWORK inbound peer must not be learned")
	}
}

func TestNoteInboundPeerLearnedSkipsNonRoutable(t *testing.T) {
	pm := NewPeerMgr(P2PModeSettings{}, mustTestnetParams(t), "/DogeGo/", net.Dialer{})
	pm.addrs = NewAddrBook()
	pm.noteInboundPeerLearned("127.0.0.1:22556", nil)
	pm.mu.Lock()
	n := len(pm.addrs.by)
	pm.mu.Unlock()
	if n != 0 {
		t.Fatalf("loopback should not be learned, got %d entries", n)
	}
}
