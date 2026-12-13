// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"testing"

	"dogego/chain"
)

func TestDiscoverLocalInterfacesIgnoresPrivate(t *testing.T) {
	t.Cleanup(clearAdvertisedLocal)
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{Mode: P2PModeBoth, Listen: true, MaxOutbound: 4, MaxInbound: 8}, p, "/DogeGo/", net.Dialer{})
	pm.DiscoverLocalInterfaces()
	if ip, _ := AdvertisedLocal(); ip != nil && !IsIPRoutable(ip) {
		t.Fatalf("advertised unroutable %v", ip)
	}
}

func TestLocalAddressRowsIncludesListenPort(t *testing.T) {
	t.Cleanup(clearAdvertisedLocal)
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{Mode: P2PModeBoth, Listen: true, MaxOutbound: 4, MaxInbound: 8}, p, "/DogeGo/", net.Dialer{})
	rows := pm.LocalAddressRows()
	if len(rows) == 0 {
		t.Fatal("expected listen localaddress")
	}
	found := false
	for _, row := range rows {
		if row["port"] == int(p.Port) {
			found = true
		}
	}
	if !found {
		t.Fatalf("rows %#v", rows)
	}
}

func TestSetMappedExternalGatewayAdvertisesListenPort(t *testing.T) {
	t.Cleanup(clearAdvertisedLocal)
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{Mode: P2PModeBoth, Listen: true, MaxOutbound: 4, MaxInbound: 8}, p, "/DogeGo/", net.Dialer{})
	pm.SetMappedExternal("203.0.113.40", int(p.Port), "gateway")
	ip, port := AdvertisedLocal()
	if !ip.Equal(net.ParseIP("203.0.113.40")) || int(port) != int(p.Port) {
		t.Fatalf("advertised %v:%d", ip, port)
	}
	rows := pm.LocalAddressRows()
	public := false
	for _, row := range rows {
		if row["address"] == "203.0.113.40" {
			public = true
		}
	}
	if !public {
		t.Fatalf("localaddresses %#v", rows)
	}
}
