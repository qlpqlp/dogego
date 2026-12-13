// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package p2p

import (
	"testing"

	"dogego/chain"
)

func TestImmediateSeedAddressesUsesFixedPeersOnly(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	got := ImmediateSeedAddresses(p)
	if len(got) == 0 {
		t.Fatal("mainnet must have fixed seeds so first getheaders can start without DNS")
	}
	if len(got) > len(p.FixedPeers) {
		t.Fatalf("immediate seeds %d > fixed %d", len(got), len(p.FixedPeers))
	}
	fixed := make(map[string]struct{}, len(p.FixedPeers))
	for _, a := range p.FixedPeers {
		fixed[a] = struct{}{}
	}
	for _, a := range got {
		if _, ok := fixed[a]; !ok {
			t.Fatalf("unexpected immediate seed %q", a)
		}
	}
}

func TestMergeHostPortsFirstWins(t *testing.T) {
	got := MergeHostPorts(
		[]string{"a:1", "b:1"},
		[]string{"b:1", "c:1"},
		nil,
		[]string{"", "d:1"},
	)
	if len(got) != 4 || got[0] != "a:1" || got[1] != "b:1" || got[2] != "c:1" || got[3] != "d:1" {
		t.Fatalf("got %v", got)
	}
}
