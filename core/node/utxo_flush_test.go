// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleFlightSkipsOverlap(t *testing.T) {
	var gate atomic.Bool
	started := make(chan struct{})
	release := make(chan struct{})
	first := runSingleFlight(&gate, func() {
		close(started)
		<-release
	})
	if !first {
		t.Fatal("first flush should start")
	}
	<-started
	if runSingleFlight(&gate, func() { t.Error("second flush must not run") }) {
		t.Fatal("overlap must be skipped")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for gate.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if gate.Load() {
		t.Fatal("flight flag stuck")
	}
	if !runSingleFlight(&gate, func() {}) {
		t.Fatal("a later flush should start")
	}
}
