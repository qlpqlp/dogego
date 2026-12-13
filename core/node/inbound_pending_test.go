// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"fmt"
	"testing"
)

func TestInboundPendingLimiterPerIPAndGlobal(t *testing.T) {
	l := &inboundPendingLimiter{byIP: make(map[string]int)}
	for i := 0; i < maxPendingInboundPerIP; i++ {
		if !l.acquire(fmt.Sprintf("203.0.113.5:%d", 40000+i)) {
			t.Fatalf("slot %d refused", i)
		}
	}
	if l.acquire("203.0.113.5:50000") {
		t.Fatal("per-IP cap not enforced")
	}
	l.release("203.0.113.5:40000")
	if !l.acquire("203.0.113.5:50001") {
		t.Fatal("released slot not reusable")
	}

	g := &inboundPendingLimiter{byIP: make(map[string]int)}
	for i := 0; i < maxPendingInboundHandshakes; i++ {
		if !g.acquire(fmt.Sprintf("198.51.100.%d:1000", i)) {
			t.Fatalf("global slot %d refused", i)
		}
	}
	if g.acquire("192.0.2.1:1000") {
		t.Fatal("global cap not enforced")
	}
}

func TestRecoverPeerPanicValueClosesConn(t *testing.T) {
	closed := false
	recoverPeerPanicValue("boom", "test", "203.0.113.9:1", nil, func() { closed = true })
	if !closed {
		t.Fatal("panic recovery must close the peer")
	}
	closed = false
	recoverPeerPanicValue(nil, "test", "203.0.113.9:1", nil, func() { closed = true })
	if closed {
		t.Fatal("no panic must not close the peer")
	}
}
