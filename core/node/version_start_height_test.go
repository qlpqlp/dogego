// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "testing"

func TestAdvertisedVersionStartHeightClamps(t *testing.T) {
	t.Cleanup(func() { SetAdvertisedVersionStartHeight(0) })
	SetAdvertisedVersionStartHeight(-1)
	if AdvertisedVersionStartHeight() != 0 {
		t.Fatalf("neg %d", AdvertisedVersionStartHeight())
	}
	SetAdvertisedVersionStartHeight(6_413_932)
	if AdvertisedVersionStartHeight() != 6_413_932 {
		t.Fatalf("got %d", AdvertisedVersionStartHeight())
	}
}
