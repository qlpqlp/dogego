// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"

	"dogego/wire"
)

func TestObserveAdvertisedStartHeightRecordsDogecoinPeers(t *testing.T) {
	bs := &BlockStoreCtx{}
	SetAdvertisedHeightSink(bs)
	t.Cleanup(func() { SetAdvertisedHeightSink(nil) })

	observeAdvertisedStartHeight(&wire.DecodedVersion{
		StartHeight: 6_000_000,
		UserAgent:   "/Bells:3.0.0/",
	})
	if bs.NetworkHeaderHeight() != 0 {
		t.Fatalf("altcoin UA must not set network height, got %d", bs.NetworkHeaderHeight())
	}

	observeAdvertisedStartHeight(&wire.DecodedVersion{
		StartHeight: 6_123_456,
		UserAgent:   "/DogeGo:1.0.0/",
	})
	if got := bs.NetworkHeaderHeight(); got != 6_123_456 {
		t.Fatalf("dogecoin handshake height=%d", got)
	}
}

func TestRobustMaxStartHeightKeepsMainnetTipAmongMidIBDCluster(t *testing.T) {
	// Live freeze: peers at ~3.2M plus one at 6.39M - 2× rule must not drop the tip peer
	// while the cluster itself is still below headerIBDShortStallThrough.
	got := robustMaxStartHeight([]int32{3_200_000, 3_199_500, 6_390_000})
	if got != 6_390_000 {
		t.Fatalf("got %d want 6390000 (mid-IBD cluster must not veto tip peer)", got)
	}
	// Near tip, a lone 2× outlier is still dropped (altcoin / corrupt height).
	got = robustMaxStartHeight([]int32{6_380_698, 6_380_709, 13_037_893})
	if got != 6_380_709 {
		t.Fatalf("got %d want cluster max 6380709", got)
	}
}
