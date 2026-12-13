// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"net"
	"testing"
	"time"

	"dogego/chain"
)

// Regression: AddrSample used to call advertisedServices() while holding pm.mu.Lock,
// which re-locked the same mutex and froze getaddr + getconnectioncount / getpeerinfo.
func TestAddrSampleDoesNotDeadlockUnderPeerMgrLock(t *testing.T) {
	s, _ := ParseP2PMode("both", 8, 12)
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	pm := NewPeerMgr(s, p, "/DogeGo:test/", net.Dialer{})
	pm.SetLocalServices(p.NodeNetwork)
	book := NewAddrBook()
	book.AddSeen(fmt.Sprintf("203.0.113.10:%d", p.Port))
	pm.SetAddrBook(book)

	done := make(chan struct{})
	go func() {
		_ = pm.AddrSample(8)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("AddrSample deadlocked (likely nested PeerMgr lock via advertisedServices)")
	}
}
