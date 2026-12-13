// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"

	"dogego/chain"
	"dogego/wire"
)

func TestUnusableSyncPeerBellsAndShortTip(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	bells := &wire.DecodedVersion{UserAgent: "/Bells:3.0.0/", StartHeight: 1236098}
	if got := unusableSyncPeer(bells, p, 4985660); got == "" {
		t.Fatal("expected Bells UA reject")
	}
	doge := &wire.DecodedVersion{UserAgent: "/Shibetoshi:1.14.9/", StartHeight: 6379000}
	if got := unusableSyncPeer(doge, p, 4985660); got != "" {
		t.Fatalf("dogecoin peer rejected: %s", got)
	}
	behind := &wire.DecodedVersion{UserAgent: "/Shibetoshi:1.14.9/", StartHeight: 100000}
	if got := unusableSyncPeer(behind, p, 4985660); got == "" {
		t.Fatal("expected short-tip reject")
	}
	nearTip := &wire.DecodedVersion{UserAgent: "/Shibetoshi:1.14.9/", StartHeight: 4985600}
	if got := unusableSyncPeer(nearTip, p, 4985660); got != "" {
		t.Fatalf("near-tip peer rejected: %s", got)
	}
	if got := unusableSyncPeer(behind, p, -1); got != "" {
		t.Fatalf("inbound height check must be skipped: %s", got)
	}
}
