// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package cgnat

import (
	"net"
	"testing"
)

func TestExternalIPLikelyCGNAT(t *testing.T) {
	if !externalIPLikelyCGNAT(net.ParseIP("100.64.1.2")) {
		t.Fatal("RFC6598")
	}
	if !externalIPLikelyCGNAT(net.ParseIP("192.168.1.1")) {
		t.Fatal("RFC1918")
	}
	if externalIPLikelyCGNAT(net.ParseIP("203.0.113.10")) {
		t.Fatal("public")
	}
}

func TestLikelyCgnatMode(t *testing.T) {
	if !Likely(nil, "cgnat", "auto", 22556) {
		t.Fatal("cgnat mode")
	}
}

// Probe must settle without touching the network for the cases the wizard
// can answer from settings alone.
func TestProbeSettingsOnlyReasons(t *testing.T) {
	cases := []struct {
		mode, upnp string
		likely     bool
		reason     string
	}{
		{"cgnat", "auto", true, ReasonModeCGNAT},
		{"spv", "auto", false, ReasonNoInbound},
		{"", "auto", false, ReasonNoInbound},
		{"both", "disable", true, ReasonUPnPDisabled},
		{"classic", "false", true, ReasonUPnPDisabled},
	}
	for _, c := range cases {
		r := Probe(nil, c.mode, c.upnp, 22556)
		if r.Probed {
			t.Fatalf("%s/%s: must not run a UPnP probe", c.mode, c.upnp)
		}
		if r.Likely != c.likely || r.Reason != c.reason {
			t.Fatalf("%s/%s: likely=%v reason=%q want %v %q", c.mode, c.upnp, r.Likely, r.Reason, c.likely, c.reason)
		}
	}
}

func TestSharedAddressSpace(t *testing.T) {
	if !isSharedAddressSpace(net.ParseIP("100.127.255.254")) || !isSharedAddressSpace(net.ParseIP("100.64.0.0")) {
		t.Fatal("100.64.0.0/10 edges")
	}
	if isSharedAddressSpace(net.ParseIP("100.63.255.255")) || isSharedAddressSpace(net.ParseIP("100.128.0.0")) {
		t.Fatal("outside /10")
	}
	if isSharedAddressSpace(net.ParseIP("2001:db8::1")) {
		t.Fatal("IPv6 is never shared space")
	}
}
