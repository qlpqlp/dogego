// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"net"
	"testing"
	"time"

	"dogego/chain"
	"dogego/wire"
)

// servePeerHandshake answers one version handshake with a test-only peer
// version (fixed nonce, height 1) and reports when the connection closes.
func servePeerHandshake(t *testing.T, ln net.Listener, p chain.Params, closed chan<- struct{}) {
	t.Helper()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer close(closed)
		defer c.Close()
		for {
			cmd, _, err := wire.ReadMessageMax(c, p.Magic, 1<<20)
			if err != nil {
				return
			}
			if cmd == "version" {
				tcp := c.RemoteAddr().(*net.TCPAddr)
				ver := wire.BuildVersionPayload(p.ProtocolVersion, p.NodeNetwork, tcp.IP, uint16(tcp.Port), 0x5eed5eed, "/Shibetoshi:1.14.9/", 1, true)
				if wire.WriteMessage(c, p.Magic, "version", ver) != nil || wire.WriteMessage(c, p.Magic, "verack", nil) != nil {
					return
				}
			}
		}
	}()
}

// The maintainer dials addnode targets with a short timeout. The session must
// outlive that timeout; it used to end one read tick after the dial returned.
func TestDialMissingPreferredSessionOutlivesDialTimeout(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	closed := make(chan struct{})
	servePeerHandshake(t, ln, p, closed)

	addr := ln.Addr().String()
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo:test/", net.Dialer{})
	pm.SetPreferredPeers([]string{addr})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pm.dialMissingPreferred(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for !pm.HasSession(addr) {
		if time.Now().After(deadline) {
			t.Fatal("addnode session never attached")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(10 * headerTipFollowReadIdle)
	select {
	case <-closed:
		t.Fatal("addnode session closed after the dial returned")
	default:
	}
	if !pm.HasSession(addr) {
		t.Fatal("addnode session dropped after the dial returned")
	}

	cancel()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("session did not stop with the peer manager context")
	}
}

func TestAddnodeMaintainerRetryInterval(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, p, "/DogeGo:test/", net.Dialer{})
	const addr = "192.0.2.7:22556"
	t0 := time.Unix(1_800_000_000, 0)
	if !pm.beginAddnodeDialAt(addr, t0) {
		t.Fatal("first dial refused")
	}
	if pm.beginAddnodeDialAt(addr, t0) {
		t.Fatal("concurrent dial allowed")
	}
	pm.endAddnodeDial(addr)
	if pm.beginAddnodeDialAt(addr, t0.Add(2*time.Second)) {
		t.Fatal("redial allowed on the next 2 s refill tick")
	}
	if !pm.beginAddnodeDialAt(addr, t0.Add(addnodeRetryInterval)) {
		t.Fatal("redial refused after the retry interval")
	}
}
