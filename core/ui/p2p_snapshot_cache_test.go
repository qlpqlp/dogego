// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"strings"
	"testing"
	"time"
)

func TestStoreP2PSnapshotCacheKeepsLivePeerCountsOnDialingStub(t *testing.T) {
	p2pSnapCache.mu.Lock()
	p2pSnapCache.s = map[string]any{
		"connections_outbound":     14,
		"block_assist_connections": 8,
		"ibd_progress":             map[string]any{"blocks_per_minute": 120.0},
		"primary_peer":             "1.2.3.4:22556",
		"dogego_sync_activity": map[string]any{
			"headline": "Downloading block bodies from height 100",
			"detail":   "256 batch(es) in flight",
		},
	}
	p2pSnapCache.at = time.Now()
	p2pSnapCache.mu.Unlock()
	t.Cleanup(func() {
		p2pSnapCache.mu.Lock()
		p2pSnapCache.s = nil
		p2pSnapCache.at = time.Time{}
		p2pSnapCache.mu.Unlock()
	})

	storeP2PSnapshotCache(map[string]any{
		"wired":                true,
		"peer_dialing":         true,
		"connections_outbound": 0,
		"connections_inbound":  0,
		"connections_total":    0,
		"health":               "starting",
		"dogego_sync_activity": map[string]any{
			"headline": "Connecting to peers",
			"detail":   "Dialing DNS seeds",
		},
	})
	got := cachedP2PSnapshot(time.Minute)
	if got == nil {
		t.Fatal("cache empty")
	}
	if n, _ := p2pCountField(got["connections_outbound"]); n != 14 {
		t.Fatalf("outbound=%v want 14", got["connections_outbound"])
	}
	if n, _ := p2pCountField(got["block_assist_connections"]); n != 8 {
		t.Fatalf("assist=%v want 8", got["block_assist_connections"])
	}
	if act, _ := got["dogego_sync_activity"].(map[string]any); act != nil {
		if h, _ := act["headline"].(string); strings.Contains(h, "Connecting to peers") {
			t.Fatalf("dialing stub must not overwrite live sync activity: %#v", act)
		}
	}
}
