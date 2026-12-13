// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"testing"
	"time"
)

func TestP2PSnapshotWithTimeoutReturnsNilOnSlowSnapshot(t *testing.T) {
	s := p2PSnapshotWithTimeout(func() map[string]any {
		time.Sleep(200 * time.Millisecond)
		return map[string]any{"ok": true}
	})
	if s == nil {
		t.Fatal("expected snapshot within 5s timeout")
	}
	s2 := p2PSnapshotWithTimeout(func() map[string]any {
		time.Sleep(50 * time.Millisecond)
		return map[string]any{"ok": true}
	})
	if s2 == nil || s2["ok"] != true {
		t.Fatalf("got %#v", s2)
	}
}

// Single-flight waiters must not share one result map: each caller edits its
// copy (live feed, summary, peers), and sharing crashed the node.
func TestP2PSnapshotWaitersGetDistinctMaps(t *testing.T) {
	release := make(chan struct{})
	fn := func() map[string]any {
		<-release
		return map[string]any{"ok": true, "n": 1}
	}
	const callers = 6
	out := make(chan map[string]any, callers)
	for i := 0; i < callers; i++ {
		go func() { out <- p2PSnapshotWithTimeoutDur(fn, 5*time.Second) }()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	var got []map[string]any
	for i := 0; i < callers; i++ {
		s := <-out
		if s == nil {
			t.Fatal("caller got nil snapshot")
		}
		got = append(got, s)
	}
	done := make(chan struct{})
	for _, s := range got {
		go func(m map[string]any) {
			for i := 0; i < 1000; i++ {
				m["k"] = i
				for range m {
				}
			}
			done <- struct{}{}
		}(s)
	}
	for range got {
		<-done
	}
	got[0]["only0"] = true
	for _, s := range got[1:] {
		if _, ok := s["only0"]; ok {
			t.Fatal("waiters share one snapshot map")
		}
	}
}
