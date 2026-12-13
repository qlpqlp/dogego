// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

func TestSyncActivityNotStalledDuringBodyIBD(t *testing.T) {
	syncActivity.mu.Lock()
	syncActivity.lastProgressAt = time.Now().Add(-10 * time.Minute)
	syncActivity.lastProgress = "validated headers"
	syncActivity.lastKind = "headers"
	syncActivity.mu.Unlock()
	t.Cleanup(func() {
		syncActivity.mu.Lock()
		syncActivity.lastProgressAt = time.Time{}
		syncActivity.lastProgress = ""
		syncActivity.lastKind = ""
		syncActivity.mu.Unlock()
	})

	snap := BuildSyncActivitySnapshot(SyncActivityInput{
		HeaderTip:        534_000,
		ContiguousBodies: 400,
		BlocksPerMinute:  7.2,
		LowestMissing:    401,
		BlockAssistActive: true,
	})
	if stalled, _ := snap["stalled"].(bool); stalled {
		t.Fatal("expected stalled=false while body download is active")
	}
}

func TestSyncActivityHeadlineBodyIBDPause(t *testing.T) {
	snap := BuildSyncActivitySnapshot(SyncActivityInput{
		HeaderTip:            534_000,
		PeerStartHeight:      6_264_746,
		HeaderCatchUpPending: true,
		BodyIBDHeaderPaused:  true,
		ContiguousBodies:     744,
		ChainActiveHeight:    744,
		LowestMissing:        745,
		BlocksPerMinute:      2.4,
		InFlightBatches:      1,
	})
	headline, _ := snap["headline"].(string)
	if headline != "Downloading block bodies from height 745" {
		t.Fatalf("headline %q want body download, not header catch-up", headline)
	}
	tasks, _ := snap["tasks"].([]map[string]string)
	for _, task := range tasks {
		if task["name"] == "header_sync" && task["state"] != "paused" {
			t.Fatalf("header_sync task state %q want paused", task["state"])
		}
	}
}

func TestSyncActivityStalledWhenNoBodyProgress(t *testing.T) {
	syncActivity.mu.Lock()
	syncActivity.lastProgressAt = time.Now().Add(-10 * time.Minute)
	syncActivity.lastProgress = "validated headers"
	syncActivity.mu.Unlock()
	t.Cleanup(func() {
		syncActivity.mu.Lock()
		syncActivity.lastProgressAt = time.Time{}
		syncActivity.lastProgress = ""
		syncActivity.mu.Unlock()
	})

	snap := BuildSyncActivitySnapshot(SyncActivityInput{
		HeaderTip:        534_000,
		ContiguousBodies: 400,
		LowestMissing:    -1,
	})
	if stalled, _ := snap["stalled"].(bool); !stalled {
		t.Fatal("expected stalled=true with large header/body gap and no body activity")
	}
}

func TestSyncActivityHeadlinePrefersBodyDownloadOverConnect(t *testing.T) {
	snap := BuildSyncActivitySnapshot(SyncActivityInput{
		HeaderTip:         6_335_103,
		ContiguousBodies:  54_506,
		ChainActiveHeight: 6_702,
		ConnectLag:        47_804,
		LowestMissing:     54_507,
		BlocksPerMinute:   1.9,
		InFlightBatches:   79,
	})
	headline, _ := snap["headline"].(string)
	if headline != "Downloading block bodies from height 54507" {
		t.Fatalf("headline %q want body download during download-first IBD", headline)
	}
	tasks, _ := snap["tasks"].([]map[string]string)
	found := false
	for _, task := range tasks {
		if task["name"] == "connect_catchup" {
			found = true
			if task["state"] != "deferred" {
				t.Fatalf("connect_catchup state %q want deferred", task["state"])
			}
		}
	}
	if !found {
		t.Fatal("expected deferred connect_catchup task")
	}
}

func TestSyncActivityHeadlineTipFollowWhenPeerAhead(t *testing.T) {
	snap := BuildSyncActivitySnapshot(SyncActivityInput{
		HeaderTip:         6382376,
		PeerStartHeight:   6382402,
		ContiguousBodies:  6382376,
		ChainActiveHeight: 49938,
		ConnectLag:        6332438,
	})
	headline, _ := snap["headline"].(string)
	if headline != "Catching up headers (6382376 / ~6382402)" {
		t.Fatalf("headline %q want header tip-follow while Core is 26 ahead", headline)
	}
	tasks, _ := snap["tasks"].([]map[string]string)
	for _, task := range tasks {
		if task["name"] == "header_sync" {
			if task["state"] == "idle" {
				t.Fatal("header_sync must not idle while advertised peer height is ahead")
			}
			return
		}
	}
	t.Fatal("expected header_sync task")
}

func TestSyncActivityHeadlineLatchedCatchUpAtLiveTip(t *testing.T) {
	snap := BuildSyncActivitySnapshot(SyncActivityInput{
		HeaderTip:            6_413_376,
		PeerStartHeight:      6_413_248,
		HeaderCatchUpPending: true,
		ContiguousBodies:     6_413_376,
		ChainActiveHeight:    6_413_375,
		ConnectLag:           1,
		HeaderTipAgeSec:      185,
	})
	headline, _ := snap["headline"].(string)
	if headline != "Synced through local header tip" {
		t.Fatalf("headline %q want synced; a fresh tip must not stay on header catch-up", headline)
	}
}

func TestSyncActivityHeadlineStaleHeaderTip(t *testing.T) {
	snap := BuildSyncActivitySnapshot(SyncActivityInput{
		HeaderTip:         6383292,
		PeerStartHeight:   6383292,
		ContiguousBodies:  6383292,
		ChainActiveHeight: 51786,
		ConnectLag:        6331506,
		HeaderTipAgeSec:   7746,
	})
	headline, _ := snap["headline"].(string)
	if headline != "Catching up headers (local tip 7746s old)" {
		t.Fatalf("headline %q want stale-tip chase", headline)
	}
	tasks, _ := snap["tasks"].([]map[string]string)
	for _, task := range tasks {
		if task["name"] == "header_sync" {
			if task["state"] == "idle" {
				t.Fatal("header_sync must not idle when header nTime is hours old")
			}
			return
		}
	}
	t.Fatal("expected header_sync task")
}
