// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

func TestUtxoConnectInFlightIdle(t *testing.T) {
	if UtxoConnectInFlight() {
		t.Fatal("expected idle when connect mutex is free")
	}
}

func TestUtxoConnectInFlightWhileHeld(t *testing.T) {
	ready := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_ = withUtxoConnectLock(func() error {
			close(ready)
			<-release
			return nil
		})
	}()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for connect lock")
	}
	if !UtxoConnectInFlight() {
		t.Fatal("expected in flight while connect mutex held")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	if UtxoConnectInFlight() {
		t.Fatal("expected idle after connect mutex released")
	}
}

// The primary session loop must never park behind a connect replay: while the
// lock is held tryWithUtxoConnectLock returns at once without running fn, and
// SyncUtxoCacheIfIdle on a nil/empty store is a no-op either way.
func TestTryWithUtxoConnectLockSkipsWhileHeld(t *testing.T) {
	ready := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_ = withUtxoConnectLock(func() error {
			close(ready)
			<-release
			return nil
		})
	}()
	<-ready
	start := time.Now()
	ran, err := tryWithUtxoConnectLock(func() error { t.Fatal("fn must not run while held"); return nil })
	if ran || err != nil {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("tryWithUtxoConnectLock blocked")
	}
	if err := (*BlockStoreCtx)(nil).SyncUtxoCacheIfIdle(); err != nil {
		t.Fatalf("nil store: %v", err)
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	calls := 0
	ran, err = tryWithUtxoConnectLock(func() error { calls++; return nil })
	if !ran || err != nil || calls != 1 {
		t.Fatalf("after release ran=%v err=%v calls=%d", ran, err, calls)
	}
}
