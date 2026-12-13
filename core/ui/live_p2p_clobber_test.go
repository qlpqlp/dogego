// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"testing"
)

func TestPatchLiveContiguousOnlyDoesNotClobberP2P(t *testing.T) {
	f := &LiveFeed{}
	liveP2P, _ := json.Marshal(map[string]any{
		"wired":                true,
		"connections_outbound": 12,
		"block_assist_connections": 8,
		"from_disk_snapshot":   false,
	})
	diskLive, _ := json.Marshal(map[string]any{
		"ok":                 true,
		"from_disk_snapshot": true,
		"summary":            map[string]any{"tip_height": int64(100), "contiguous_raw_height": int64(50)},
		"p2p": map[string]any{
			"from_disk_snapshot":   true,
			"connections_outbound": 0,
			"peer_dialing":         true,
		},
	})
	sumB, _ := json.Marshal(map[string]any{"tip_height": int64(100), "contiguous_raw_height": int64(50)})
	f.summaryJSON = sumB
	f.p2pJSON = liveP2P
	f.liveJSON = diskLive
	storeJSONAtomic(&f.summaryAtomic, sumB)
	storeJSONAtomic(&f.p2pAtomic, liveP2P)
	storeJSONAtomic(&f.liveAtomic, diskLive)

	f.patchLiveContiguousOnly(StartConfig{})

	var p2 map[string]any
	if err := json.Unmarshal(f.p2pJSON, &p2); err != nil {
		t.Fatal(err)
	}
	if p2["connections_outbound"] != float64(12) && p2["connections_outbound"] != 12 {
		t.Fatalf("contiguous patch must not clobber live p2p: %#v", p2)
	}
	if p2["from_disk_snapshot"] == true {
		t.Fatal("live p2p must not regain from_disk_snapshot")
	}
}
