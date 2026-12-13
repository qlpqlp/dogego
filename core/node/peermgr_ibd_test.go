// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"testing"
	"time"
)

func TestMaintainerTickIntervalIBD(t *testing.T) {
	pm := NewPeerMgr(P2PModeSettings{MaxOutbound: 4}, mustTestnetParams(t), "/DogeGo/", net.Dialer{})
	raw := &progressiveRawState{}
	raw.SetSyncParallelism(2)
	pm.SetRelayEnv(RelayEnv{RawFill: raw})
	// No outbound sessions yet: refill on the short cadence in any sync state.
	if got := pm.maintainerTickInterval(); got != peerMaintainerIntervalRefill {
		t.Fatalf("below target want refill interval, got %v", got)
	}
	raw.mu.Lock()
	raw.idleFull = true
	raw.mu.Unlock()
	if got := pm.maintainerTickInterval(); got != peerMaintainerIntervalRefill {
		t.Fatalf("caught up but below target want refill interval, got %v", got)
	}
	if peerMaintainerIntervalRefill > 2*time.Second {
		t.Fatalf("refill must retry within 2s, got %v", peerMaintainerIntervalRefill)
	}
}

func TestMaintainerIntervalStates(t *testing.T) {
	cases := []struct {
		broadcast, below, ibd bool
		want                  time.Duration
	}{
		{false, false, false, peerMaintainerIntervalNormal},
		{false, false, true, peerMaintainerIntervalIBD},
		{false, true, false, peerMaintainerIntervalRefill},
		{false, true, true, peerMaintainerIntervalRefill},
		{true, false, false, txBroadcastTick},
	}
	for _, c := range cases {
		if got := maintainerInterval(c.broadcast, c.below, c.ibd); got != c.want {
			t.Fatalf("broadcast=%v below=%v ibd=%v got %v want %v", c.broadcast, c.below, c.ibd, got, c.want)
		}
	}
}
