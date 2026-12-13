// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"testing"
	"time"
)

// Test-only fixture blocks: bulk replay must still commit once the last flush is old.
func TestBulkReplayFlushesByAge(t *testing.T) {
	disk, _, err := OpenUtxoCache(t.TempDir(), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	disk.BeginBulkReplay()
	defer disk.EndBulkReplay()
	if err := disk.ApplyParsedTxs(testChainTxs(t, 0, nil, 0, false), 0); err != nil {
		t.Fatal(err)
	}
	if got := disk.FlushedTipHeight(); got >= 0 {
		t.Fatalf("young bulk window flushed early: durable tip %d", got)
	}
	disk.mu.Lock()
	disk.lastFlushAt = time.Now().Add(-BulkReplayFlushMaxAge - time.Second)
	disk.mu.Unlock()
	if err := disk.ApplyParsedTxs(testChainTxs(t, 1, nil, 0, false), 1); err != nil {
		t.Fatal(err)
	}
	if got := disk.FlushedTipHeight(); got != 1 {
		t.Fatalf("old bulk window not flushed: durable tip %d want 1", got)
	}
}
