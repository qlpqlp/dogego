// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "testing"

func TestCapFetchWantToHeaderTip(t *testing.T) {
	if got := capFetchWantToHeaderTip(6385021, 6385020); got != 6385020 {
		t.Fatalf("live tip: want %d got %d (must not demand a body with no header)", 6385020, got)
	}
	if got := capFetchWantToHeaderTip(100, 6385020); got != 100 {
		t.Fatalf("body IBD: want 100 got %d", got)
	}
	if got := capFetchWantToHeaderTip(5, -1); got != 5 {
		t.Fatalf("unknown header tip must not clamp, got %d", got)
	}
}
