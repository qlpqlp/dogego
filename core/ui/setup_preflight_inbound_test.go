// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"net"
	"strings"
	"testing"

	"dogego/netfw/cgnat"
)

// Test-only probe results: each verdict must produce the right status and the
// operator guidance the wizard shows (port-forward steps or the CGNAT switch).
func TestInboundReachabilityCheckGuidance(t *testing.T) {
	const port = 22556
	lan := "192.168.1.42"

	c := inboundReachabilityCheck(cgnat.Result{Likely: true, Reason: cgnat.ReasonModeCGNAT}, "cgnat", port, false, lan)
	if c.ID != "cgnat" || c.Status != "ok" || !strings.Contains(c.Title, "CGNAT workaround") {
		t.Fatalf("mode cgnat: %+v", c)
	}

	c = inboundReachabilityCheck(cgnat.Result{Likely: true, Probed: true, Reason: cgnat.ReasonNoGateway}, "classic", port, true, lan)
	if c.Status != "warn" || len(c.Steps) < 4 {
		t.Fatalf("no gateway must warn with port-forward steps: %+v", c)
	}
	joined := strings.Join(c.Steps, "\n")
	if !strings.Contains(joined, "22556") || !strings.Contains(joined, lan) {
		t.Fatalf("steps must name the port and LAN IP: %s", joined)
	}
	if !strings.Contains(c.Message, "CGNAT") || !strings.Contains(c.Fix, "p2p_connectivity = cgnat") {
		t.Fatalf("no gateway must mention the CGNAT workaround: %+v", c)
	}

	c = inboundReachabilityCheck(cgnat.Result{Likely: true, Probed: true, UPnPOK: true, Reason: cgnat.ReasonSharedAddress, ExternalIP: net.ParseIP("100.72.3.9")}, "classic", port, true, lan)
	if c.Status != "warn" || !strings.Contains(c.Message, "100.72.3.9") || len(c.Steps) != 0 {
		t.Fatalf("shared address: port forwarding must not be suggested: %+v", c)
	}
	if !strings.Contains(c.Fix, "CGNAT workaround") {
		t.Fatalf("shared address must point at the CGNAT workaround: %+v", c)
	}

	c = inboundReachabilityCheck(cgnat.Result{Likely: false, Probed: true, UPnPOK: true, Reason: cgnat.ReasonPublic, Method: "upnp-igd2", ExternalIP: net.ParseIP("203.0.113.10")}, "classic", port, true, lan)
	if c.Status != "ok" || !strings.Contains(c.Message, "203.0.113.10") || !strings.Contains(c.Title, "reachable") {
		t.Fatalf("public: %+v", c)
	}

	c = inboundReachabilityCheck(cgnat.Result{Likely: true, Reason: cgnat.ReasonUPnPDisabled}, "classic", port, true, "")
	if c.Status != "warn" || len(c.Steps) == 0 || !strings.Contains(strings.Join(c.Steps, "\n"), "this computer's LAN IP") {
		t.Fatalf("upnp disabled without LAN IP: %+v", c)
	}

	c = inboundReachabilityCheck(cgnat.Result{Likely: false, Reason: cgnat.ReasonNoInbound}, "classic", port, false, lan)
	if c.Status != "ok" {
		t.Fatalf("no inbound mode: %+v", c)
	}

	for _, mode := range []string{"both", "cgnat"} {
		c = inboundReachabilityCheck(cgnat.Result{Likely: true, Probed: true, Reason: cgnat.ReasonNoGateway}, mode, port, true, lan)
		blob := c.Message + "\n" + c.Fix
		if strings.Contains(blob, "select the CGNAT") || strings.Contains(blob, "p2p_connectivity = cgnat") {
			t.Fatalf("%s must not recommend switching to CGNAT: %+v", mode, c)
		}
		if mode == "both" && !strings.Contains(c.Fix, "already enabled") {
			t.Fatalf("both should say the relay is already on: %+v", c)
		}
	}
}

// Operator-facing text must not use em dashes (project style: plain " - ").
func TestInboundReachabilityCheckNoEmDash(t *testing.T) {
	reasons := []string{cgnat.ReasonModeCGNAT, cgnat.ReasonUPnPDisabled, cgnat.ReasonNoGateway, cgnat.ReasonSharedAddress, cgnat.ReasonPrivateWAN, cgnat.ReasonPublic, cgnat.ReasonNoInbound}
	for _, mode := range []string{"classic", "both", "cgnat"} {
		for _, r := range reasons {
			c := inboundReachabilityCheck(cgnat.Result{Reason: r, ExternalIP: net.ParseIP("100.64.0.1"), Method: "nat-pmp"}, mode, 22556, true, "10.0.0.5")
			all := c.Title + c.Message + c.Fix + strings.Join(c.Steps, "")
			if strings.ContainsAny(all, "\u2014\u2013") {
				t.Fatalf("%s/%s: em/en dash in operator text: %q", mode, r, all)
			}
		}
	}
}
