// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"net"
	"testing"

	"dogego/chain"
)

func TestPeerMgrSetMaxConnections(t *testing.T) {
	s, _ := ParseP2PMode("both", 8, 12)
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(s, p, "/DogeGo/", net.Dialer{})
	if err := pm.SetMaxConnections(7); err == nil {
		t.Fatal("expected error below minimum")
	}
	if err := pm.SetMaxConnections(16); err != nil {
		t.Fatal(err)
	}
	pm.mu.Lock()
	got := pm.p2p.MaxOutbound
	pm.mu.Unlock()
	if got != 16 {
		t.Fatalf("max outbound = %d", got)
	}
}

func TestPickOutboundDialBatchDistinct(t *testing.T) {
	s, _ := ParseP2PMode("both", 32, 12)
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(s, p, "/DogeGo/", net.Dialer{})
	port := fmt.Sprintf("%d", p.Port)
	pm.seedCandidates([]string{
		"1.1.1.1:" + port,
		"2.2.2.2:" + port,
		"3.3.3.3:" + port,
		"4.4.4.4:" + port,
		"5.5.5.5:" + port,
	}, "")
	got := pm.pickOutboundDialBatch(4)
	if len(got) != 4 {
		t.Fatalf("batch len=%d want 4: %v", len(got), got)
	}
	seen := map[string]bool{}
	for _, a := range got {
		if seen[a] {
			t.Fatalf("duplicate %s in %v", a, got)
		}
		seen[a] = true
	}
	if pm.outboundRelayWant() != 31 {
		t.Fatalf("relay want=%d (maxoutbound 32, not IBD)", pm.outboundRelayWant())
	}
}

func TestDefaultP2PPortKeepsNetworkAndListen(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{Listen: true, MaxOutbound: 4}, p, "/DogeGo/", net.Dialer{})
	pm.SetListenPort(42556)
	if !pm.defaultP2PPort(fmt.Sprintf("1.2.3.4:%d", p.Port)) {
		t.Fatal("network default port must stay dialable")
	}
	if !pm.defaultP2PPort("1.2.3.4:42556") {
		t.Fatal("custom listen port must stay dialable")
	}
	if pm.defaultP2PPort("1.2.3.4:32556") {
		t.Fatal("a different custom port is only for manual addnode")
	}
}
