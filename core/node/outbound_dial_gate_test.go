// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOutboundDialGateCapsConcurrency(t *testing.T) {
	// Drain any leftover slots from other tests.
	for outboundDialInFlight() > 0 {
		releaseOutboundDial()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var started atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < maxOutboundDialInFlight+8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !acquireOutboundDial(ctx) {
				return
			}
			started.Add(1)
			time.Sleep(50 * time.Millisecond)
			releaseOutboundDial()
		}()
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if n := outboundDialInFlight(); n > maxOutboundDialInFlight {
			t.Fatalf("in-flight dials %d > cap %d", n, maxOutboundDialInFlight)
		}
		time.Sleep(5 * time.Millisecond)
	}
	wg.Wait()
	if started.Load() < int32(maxOutboundDialInFlight) {
		t.Fatalf("started=%d want at least %d", started.Load(), maxOutboundDialInFlight)
	}
}
