// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"testing"

	"dogego/chain"
	"dogego/wire"
)

func TestNoteSeenLocalAdvertisesPublicListenAddress(t *testing.T) {
	t.Cleanup(clearAdvertisedLocal)
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{Mode: P2PModeBoth, Listen: true, MaxOutbound: 4, MaxInbound: 8}, p, "/DogeGo/", net.Dialer{})
	pm.mu.Lock()
	pm.listenPort = int(p.Port)
	pm.mu.Unlock()
	pm.noteSeenLocal(&wire.DecodedVersion{
		AddrYouIP:   net.IPv4(203, 0, 113, 10),
		AddrYouPort: uint16(p.Port),
	})
	ip, port := AdvertisedLocal()
	if !ip.Equal(net.IPv4(203, 0, 113, 10)) || int(port) != int(p.Port) {
		t.Fatalf("advertised %v:%d", ip, port)
	}
	pm.noteSeenLocal(&wire.DecodedVersion{
		AddrYouIP:   net.IPv4(192, 168, 1, 113),
		AddrYouPort: uint16(p.Port),
	})
	ip, _ = AdvertisedLocal()
	if !ip.Equal(net.IPv4(203, 0, 113, 10)) {
		t.Fatalf("private peer address replaced public: %v", ip)
	}
}

func TestNoteSeenLocalUsesListenPortFromOutboundPeer(t *testing.T) {
	t.Cleanup(clearAdvertisedLocal)
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{Mode: P2PModeBoth, Listen: true, MaxOutbound: 4, MaxInbound: 8}, p, "/DogeGo/", net.Dialer{})
	pm.noteSeenLocal(&wire.DecodedVersion{
		AddrYouIP:   net.IPv4(198, 51, 100, 20),
		AddrYouPort: 54321,
	})
	ip, port := AdvertisedLocal()
	if !ip.Equal(net.IPv4(198, 51, 100, 20)) || int(port) != int(p.Port) {
		t.Fatalf("advertised %v:%d want public IP and listen port %d", ip, port, p.Port)
	}
}
