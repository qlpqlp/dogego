// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"net"
	"runtime/debug"
	"sync"

	"dogego/applog"
)

const (
	// maxPendingInboundHandshakes bounds sockets that have not finished
	// version/verack, so a flood of bare TCP connects cannot pin goroutines.
	maxPendingInboundHandshakes = 64
	// maxPendingInboundPerIP still allows a few peers behind one NAT.
	maxPendingInboundPerIP = 4
)

type inboundPendingLimiter struct {
	mu    sync.Mutex
	total int
	byIP  map[string]int
}

var inboundPending = &inboundPendingLimiter{byIP: make(map[string]int)}

func inboundPendingKey(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// acquire reserves a pending handshake slot; release must be called once.
func (l *inboundPendingLimiter) acquire(addr string) bool {
	key := inboundPendingKey(addr)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= maxPendingInboundHandshakes || l.byIP[key] >= maxPendingInboundPerIP {
		return false
	}
	l.total++
	l.byIP[key]++
	return true
}

func (l *inboundPendingLimiter) release(addr string) {
	key := inboundPendingKey(addr)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total > 0 {
		l.total--
	}
	if n := l.byIP[key]; n <= 1 {
		delete(l.byIP, key)
	} else {
		l.byIP[key] = n - 1
	}
}

// recoverPeerPanicValue turns a panic inside one peer's goroutine into a
// disconnect plus ban instead of crashing the whole node. r must come from
// recover() called directly in the deferred closure.
func recoverPeerPanicValue(r any, where, addr string, mb *MisbehaviorTracker, closeFn func()) {
	if r == nil {
		return
	}
	applog.Line("net", fmt.Sprintf("PANIC in %s for peer %s: %v (peer dropped)", where, addr, r))
	applog.Debugf("peer", "panic stack %s %s:\n%s", where, addr, debug.Stack())
	if closeFn != nil {
		closeFn()
	}
	if mb != nil && addr != "" {
		mb.Note(addr, misbehaviorBanThreshold, "panic while handling peer data")
	}
}
