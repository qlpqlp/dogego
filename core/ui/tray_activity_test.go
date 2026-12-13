// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import "testing"

func TestTrayActivityRoundTrip(t *testing.T) {
	SetTrayActivity(4, true)
	peers, mining := TrayActivity()
	if peers != 4 || !mining {
		t.Fatalf("peers %d mining %v", peers, mining)
	}
	SetTrayActivity(-1, false)
	peers, mining = TrayActivity()
	if peers != 0 || mining {
		t.Fatalf("peers %d mining %v", peers, mining)
	}
}

func TestTrayAssetsEmbedded(t *testing.T) {
	if len(TrayIdlePNG()) < 32 {
		t.Fatal("idle png missing")
	}
	if len(TrayMiningGIF()) < 32 || string(TrayMiningGIF()[:6]) != "GIF89a" && string(TrayMiningGIF()[:6]) != "GIF87a" {
		t.Fatal("mining gif missing")
	}
	if len(TrayRunningGIF()) < 32 {
		t.Fatal("running gif missing")
	}
}
