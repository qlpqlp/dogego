// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package mining

import (
	"context"
	"testing"
	"time"
)

func TestSearchRejectsBadHeader(t *testing.T) {
	ctx := context.Background()
	_, ok, info := Search(ctx, make([]byte, 75), 0x1e0ffff0, false, 1)
	if ok {
		t.Fatal("expected failure for short header")
	}
	if info.Backend != "cpu" {
		t.Fatalf("backend=%q", info.Backend)
	}
}

// The dashboard reads mining.Snapshot while a search round is still running. Workers
// flush their attempts as they go, so the lifetime counter moves during the round and
// the rate is positive before the round ends.
func TestSearchCPUReportsHashesWhileRunning(t *testing.T) {
	resetStatsForTest()
	header76 := make([]byte, 76)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Difficulty 1 pow-limit target is far too hard to hit here; the round runs
		// until the context is canceled.
		Search(ctx, header76, 0x1b00ffff, false, 1<<40)
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, total, _ := Snapshot()
		if total >= cpuHashFlushEvery {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("no hashes reported during a running search (total=%d)", total)
		}
		time.Sleep(20 * time.Millisecond)
	}
	hr, _, _ := Snapshot()
	cancel()
	<-done
	if hr <= 0 {
		t.Fatalf("hashrate=%v want > 0 while the round is running", hr)
	}
}

func TestSearchCPUPreferGPUFalse(t *testing.T) {
	// Dogecoin pow-limit (~2^20 work) makes "find a nonce" too slow for unit tests.
	// Exercise preferGPU=false path with a tiny try budget and assert CPU backend.
	header76 := make([]byte, 76)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _, info := Search(ctx, header76, 0x1e0ffff0, false, 2)
	if info.Backend != "cpu" {
		t.Fatalf("preferGPU=false should report cpu backend, got %+v", info)
	}
}
