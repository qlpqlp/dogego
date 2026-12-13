// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"dogego/chain"
)

// Both ends of a loopback connection run in this process, as when a node dials
// its own LAN address or a DNS name that hairpins back to it. Neither side may
// complete the handshake, and the dialed name (not the inbound source port) is
// what gets remembered.
func TestHandshakeRejectsSelfConnection(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	dialName := "localhost:" + port
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type inRes struct {
		err    error
		source string
	}
	inCh := make(chan inRes, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			inCh <- inRes{err: err}
			return
		}
		defer c.Close()
		unmark := markInboundHandshake(c)
		_, err = Handshake(ctx, c, p, "/DogeGo:test/", 0)
		unmark()
		inCh <- inRes{err: err, source: c.RemoteAddr().String()}
	}()
	c, _, err := DialP2POutbound(ctx, net.Dialer{}, dialName)
	if err != nil {
		t.Fatal(err)
	}
	_, outErr := Handshake(ctx, c, p, "/DogeGo:test/", 0)
	c.Close()
	in := <-inCh
	if !errors.Is(outErr, ErrConnectedToSelf) && !errors.Is(in.err, ErrConnectedToSelf) {
		t.Fatalf("self-connection accepted: outbound %v, inbound %v", outErr, in.err)
	}
	if outErr == nil || in.err == nil {
		t.Fatalf("one side completed a self handshake: outbound %v, inbound %v", outErr, in.err)
	}
	if !IsSelfAddr(dialName) {
		t.Fatal("dialed hostname not remembered")
	}
	if !IsSelfAddr(c.RemoteAddr().String()) {
		t.Fatal("dialed IP not remembered")
	}
	if IsSelfAddr(in.source) {
		t.Fatal("inbound ephemeral source port must not be remembered")
	}
	if _, _, err := DialP2POutbound(ctx, net.Dialer{}, dialName); !errors.Is(err, ErrConnectedToSelf) {
		t.Fatalf("redial of self address got %v", err)
	}
}
