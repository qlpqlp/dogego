// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

func TestShouldDeferBackgroundHeaderSync(t *testing.T) {
	dedicatedHeaderSyncRunning.Store(0)
	syncActivity.mu.Lock()
	syncActivity.lastProgressAt = time.Time{}
	syncActivity.lastKind = ""
	syncActivity.mu.Unlock()

	if ShouldDeferBackgroundHeaderSync() {
		t.Fatal("expected false when dedicated not running")
	}

	dedicatedHeaderSyncRunning.Store(1)
	defer dedicatedHeaderSyncRunning.Store(0)

	if ShouldDeferBackgroundHeaderSync() {
		t.Fatal("expected false when dedicated running but no recent header progress")
	}

	NoteHeadersAppended(1, 100)
	if !ShouldDeferBackgroundHeaderSync() {
		t.Fatal("expected true when dedicated running and headers just advanced")
	}

	syncActivity.mu.Lock()
	syncActivity.lastProgressAt = time.Now().Add(-5 * time.Minute)
	syncActivity.mu.Unlock()
	if ShouldDeferBackgroundHeaderSync() {
		t.Fatal("expected false when header progress is stale")
	}
}

// The header-recovery kick inspects progress while it already holds syncActivity.mu.
// RecentHeaderSyncProgress locks that mutex again. Go mutexes are not reentrant, so
// that call deadlocked the node loop and every getdata writer.
func TestHeaderSyncProgressCheckWhileMutexHeld(t *testing.T) {
	syncActivity.mu.Lock()
	prevAt := syncActivity.lastProgressAt
	prevKind := syncActivity.lastKind
	syncActivity.lastKind = "headers"
	syncActivity.lastProgressAt = time.Now()
	done := make(chan bool, 1)
	go func() {
		done <- headerSyncMadeProgressLocked(time.Now(), headerSyncStallEarlyIBD)
	}()
	var recent bool
	select {
	case recent = <-done:
	case <-time.After(2 * time.Second):
		syncActivity.lastProgressAt = prevAt
		syncActivity.lastKind = prevKind
		syncActivity.mu.Unlock()
		t.Fatal("header progress check blocked while syncActivity.mu was already held")
	}
	syncActivity.lastProgressAt = prevAt
	syncActivity.lastKind = prevKind
	syncActivity.mu.Unlock()
	if !recent {
		t.Fatal("fresh header append must count as progress")
	}
}
