// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package upnp

import (
	"net"
	"testing"
)

func TestPublicIPv4(t *testing.T) {
	if publicIPv4(net.ParseIP("192.168.1.113")) {
		t.Fatal("lan")
	}
	if publicIPv4(net.ParseIP("10.0.0.1")) {
		t.Fatal("rfc1918")
	}
	if publicIPv4(net.ParseIP("100.64.1.2")) {
		t.Fatal("cgnat")
	}
	if !publicIPv4(net.ParseIP("203.0.113.10")) {
		t.Fatal("want documentation-range public")
	}
}
