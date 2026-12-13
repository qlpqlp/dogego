// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileBanManagerPersistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "banlist.json")
	f := LoadFileBanManager(path)
	if err := f.SetBan("192.0.2.1", "add", 3600, false); err != nil {
		t.Fatal(err)
	}
	f2 := LoadFileBanManager(path)
	list := f2.ListBanned()
	if len(list) != 1 {
		t.Fatalf("list %#v", list)
	}
	if list[0]["address"].(string) != "192.0.2.1" {
		t.Fatalf("address %#v", list[0])
	}
	until := list[0]["banned_until"].(int64)
	if until <= time.Now().Unix() {
		t.Fatalf("banned_until %d", until)
	}
	f2.ClearBanned()
	if len(f2.ListBanned()) != 0 {
		t.Fatal("expected empty after clear")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rows []banFileEntry
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("file rows %#v", rows)
	}
}

func TestFileBanManagerPersistReasonRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "banlist.json")
	f := LoadFileBanManager(path)
	if err := f.SetBanWithReason("192.0.2.2", "add", 3600, false, "auto banned: undersized stub"); err != nil {
		t.Fatal(err)
	}
	f2 := LoadFileBanManager(path)
	list := f2.ListBanned()
	if len(list) != 1 {
		t.Fatalf("list %#v", list)
	}
	if list[0]["ban_reason"] != "auto banned: undersized stub" {
		t.Fatalf("expected auto ban reason, got %v", list[0]["ban_reason"])
	}
}

func TestDropBansShorterThanKeepsLongMagicBans(t *testing.T) {
	m := NewMemoryBanManager()
	if err := m.SetBan("192.0.2.8", "add", 24*60*60, false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetBan("192.0.2.9", "add", 7*24*60*60, false); err != nil {
		t.Fatal(err)
	}
	n := m.DropBansShorterThan(25 * 60 * 60)
	if n != 1 {
		t.Fatalf("dropped %d want 1", n)
	}
	if m.IsBanned(net.ParseIP("192.0.2.8")) {
		t.Fatal("24h download-stall ban must be cleared")
	}
	if !m.IsBanned(net.ParseIP("192.0.2.9")) {
		t.Fatal("7d magic ban must remain")
	}
}

func TestDropBansMatchingReasonKeepsManualBans(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "banlist.json")
	f := LoadFileBanManager(path)
	if err := f.SetBanWithReason("192.0.2.10", "add", 3600, false, "auto banned: misbehavior (score 100, txn-mempool-conflict)"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetBanWithReason("192.0.2.11", "add", 3600, false, "manually added"); err != nil {
		t.Fatal(err)
	}
	dropped := f.DropBansMatchingReason([]string{"txn-mempool-conflict"})
	if len(dropped) != 1 || dropped[0] != "192.0.2.10" {
		t.Fatalf("dropped %#v", dropped)
	}
	if f.IsBanned(net.ParseIP("192.0.2.10")) {
		t.Fatal("policy ban must be lifted")
	}
	if !f.IsBanned(net.ParseIP("192.0.2.11")) {
		t.Fatal("manual ban must remain")
	}
	f2 := LoadFileBanManager(path)
	if f2.IsBanned(net.ParseIP("192.0.2.10")) || !f2.IsBanned(net.ParseIP("192.0.2.11")) {
		t.Fatal("persisted ban list did not match")
	}
}
