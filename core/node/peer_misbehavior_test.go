// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"testing"

	"dogego/rpc"
)

func TestMisbehaviorThresholdBans(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	m := NewMisbehaviorTracker(ban)
	m.Note("1.2.3.4:22556", 50, "test")
	if ban.IsBanned(net.ParseIP("1.2.3.4")) {
		t.Fatal("should not ban yet")
	}
	m.Note("1.2.3.4:22556", 50, "test2")
	if !ban.IsBanned(net.ParseIP("1.2.3.4")) {
		t.Fatal("should ban at 100")
	}
	if m.Score("1.2.3.4:22556") != 0 {
		t.Fatalf("score should reset after ban, got %d", m.Score("1.2.3.4:22556"))
	}
}

func TestMisbehaviorAlreadyBannedResetsScore(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	if err := ban.SetBan("5.5.5.5", "add", 3600, false); err != nil {
		t.Fatal(err)
	}
	m := NewMisbehaviorTracker(ban)
	m.Note("5.5.5.5:22556", 100, "txn-mempool-conflict")
	if m.Score("5.5.5.5:22556") != 0 {
		t.Fatalf("score %d", m.Score("5.5.5.5:22556"))
	}
	if !ban.IsBanned(net.ParseIP("5.5.5.5")) {
		t.Fatal("existing ban should stay")
	}
}

func TestDropSaturatedScoresKeepsPartial(t *testing.T) {
	ban := rpc.NewMemoryBanManager()
	m := NewMisbehaviorTracker(ban)
	m.Note("1.2.3.4:22556", 40, "partial")
	m.scores["5.6.7.8"] = 3350
	if n := m.DropSaturatedScores(); n != 1 {
		t.Fatalf("dropped %d", n)
	}
	if m.Score("1.2.3.4:22556") != 40 {
		t.Fatalf("partial score %d", m.Score("1.2.3.4:22556"))
	}
	if m.Score("5.6.7.8") != 0 {
		t.Fatalf("saturated score %d", m.Score("5.6.7.8"))
	}
}
