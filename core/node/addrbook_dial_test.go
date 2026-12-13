// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"testing"
	"time"
)

func TestRecordOutboundHandshakeResult(t *testing.T) {
	b := NewAddrBook()
	RecordOutboundDialTry(b, "93.184.216.80:22556")
	RecordOutboundHandshakeResult(b, "93.184.216.80:22556", nil)
	b.mu.Lock()
	rec := b.by["93.184.216.80:22556"]
	b.mu.Unlock()
	if rec == nil || !rec.Tried {
		t.Fatal("success should mark tried")
	}
	RecordOutboundDialTry(b, "93.184.216.81:22556")
	RecordOutboundHandshakeResult(b, "93.184.216.81:22556", errors.New("dial failed"))
	b.mu.Lock()
	rec2 := b.by["93.184.216.81:22556"]
	b.mu.Unlock()
	if rec2 == nil || rec2.Tried {
		t.Fatal("failure should not mark tried")
	}
	if rec2.Attempts < 1 {
		t.Fatal("failure should increment attempts")
	}
}

func TestAddrRecordFailCooldownAllowsRetryAfter30s(t *testing.T) {
	now := time.Now()
	r := &AddrRecord{Addr: "1.1.1.1:22556", LastTry: now.Unix(), Attempts: 1, Successes: 0}
	if r.dialScore(now) != -1<<30 {
		t.Fatal("first fail should be in cooldown")
	}
	if r.dialScore(now.Add(31*time.Second)) == -1<<30 {
		t.Fatal("first fail should be dialable after 30s")
	}
}

func TestAddrRecordIPv4BeatsUntriedIPv6(t *testing.T) {
	now := time.Now()
	v4 := &AddrRecord{Addr: "1.1.1.1:22556"}
	v6 := &AddrRecord{Addr: "[2001:db8::1]:22556"}
	if v4.dialScore(now) <= v6.dialScore(now) {
		t.Fatalf("ipv4 score %d should beat ipv6 %d", v4.dialScore(now), v6.dialScore(now))
	}
}
