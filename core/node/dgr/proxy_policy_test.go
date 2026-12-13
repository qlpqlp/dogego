// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dgr

import "testing"

func TestCheckProxyTarget(t *testing.T) {
	const own = 22556
	ok := []string{"8.8.8.8:22556", "[2001:4860::8888]:22556", "127.0.0.1:22556"}
	bad := []string{
		"127.0.0.1:22555",   // loopback, not our P2P port (RPC)
		"192.168.1.10:22556", // RFC1918
		"10.0.0.1:22556",
		"100.64.0.1:22556", // CGNAT
		"169.254.1.1:22556",
		"0.0.0.0:22556",
		"224.0.0.1:22556",
		"example.com:22556", // names are not resolved by the relay
		"8.8.8.8",
	}
	for _, p := range ok {
		if err := checkProxyTarget(p, own); err != nil {
			t.Errorf("%s: want allowed, got %v", p, err)
		}
	}
	for _, p := range bad {
		if err := checkProxyTarget(p, own); err == nil {
			t.Errorf("%s: want refused", p)
		}
	}
}

func TestCheckProxyFrameRejectsGarbage(t *testing.T) {
	magic := [4]byte{0xfa, 0xbf, 0xb5, 0xda}
	if err := checkProxyFrame([]byte("GET / HTTP/1.1\r\n\r\n"), magic); err == nil {
		t.Fatal("non-P2P bytes must not be forwarded")
	}
}
