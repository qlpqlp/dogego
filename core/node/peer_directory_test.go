// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dogego/chain"
)

func TestPeerDirectorySnapshotExpiresStaleLive(t *testing.T) {
	d := NewPeerDirectory(t.TempDir())
	d.Observe("1.1.1.1:22556", chain.ServiceNetwork, 100, "/Dogecoin:1.14/", "dns", true, 10, "")
	d.Observe("2.2.2.2:22556", chain.ServiceNetwork, 50, "/Dogecoin:1.14/", "dns", true, 10, "")
	d.mu.Lock()
	stale := d.byID["2.2.2.2:22556"]
	if stale == nil {
		d.mu.Unlock()
		t.Fatal("missing stale peer")
	}
	stale.LastSeen = time.Now().Add(-2 * time.Hour).Unix()
	d.mu.Unlock()

	snap := d.Snapshot()
	stats, _ := snap["stats"].(map[string]interface{})
	if stats["live"] != 1 {
		t.Fatalf("live=%v want 1 (stale catalog rows must not count as connected)", stats["live"])
	}
	if stats["offline"] != 1 {
		t.Fatalf("offline=%v want 1", stats["offline"])
	}
}

func TestPeerDirectoryLoadClearsPersistedLive(t *testing.T) {
	dir := t.TempDir()
	rows := []PeerDirectoryEntry{{
		ID:        "8.8.8.8:22556",
		Host:      "8.8.8.8",
		Port:      22556,
		Live:      true,
		Blocks:    100,
		Services:  chain.ServiceNetwork,
		LastSeen:  time.Now().Add(-3 * time.Hour).Unix(),
		FirstSeen: time.Now().Add(-24 * time.Hour).Unix(),
	}}
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, peerDirectoryFileName), b, 0o600); err != nil {
		t.Fatal(err)
	}
	d := NewPeerDirectory(dir)
	snap := d.Snapshot()
	stats, _ := snap["stats"].(map[string]interface{})
	if stats["live"] != 0 {
		t.Fatalf("live=%v want 0 after load (persisted live is not a TCP session)", stats["live"])
	}
}

func TestPeerDirectoryTipPrefersBestLiveFull(t *testing.T) {
	d := NewPeerDirectory(t.TempDir())
	for i := 0; i < 8; i++ {
		addr := net.JoinHostPort(fmt.Sprintf("1.1.1.%d", i+1), "22556")
		d.Observe(addr, chain.ServiceNetwork, 6_378_413, "/Dogecoin:1.14/", "dns", true, 10, "")
	}
	d.Observe("9.9.9.9:22556", chain.ServiceNetwork, 6_381_336, "/Dogecoin:1.14/", "dns", true, 10, "")
	d.Observe("8.8.8.8:22556", chain.ServiceNetwork, 13_038_058, "/Dogecoin:1.14/", "dns", true, 10, "")
	snap := d.Snapshot()
	stats, _ := snap["stats"].(map[string]interface{})
	tip := int32(0)
	switch v := stats["tip_height"].(type) {
	case int32:
		tip = v
	case int64:
		tip = int32(v)
	case float64:
		tip = int32(v)
	case int:
		tip = int32(v)
	}
	if tip != 6_381_336 {
		t.Fatalf("tip_height=%v want 6381336 (best live full, not majority/outlier)", stats["tip_height"])
	}
}
