// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import "testing"

func TestHistoryDeferReason(t *testing.T) {
	if got := HistoryDeferReason(true, 0, true, true, true, 200, false); got != "ibd_active" {
		t.Fatalf("ibd=%q", got)
	}
	if got := HistoryDeferReason(true, 0, true, true, true, 200, true); got != "scan_building" {
		t.Fatalf("bodies at tip during IBD flag must not block with ibd_active, got %q", got)
	}
	if got := HistoryDeferReason(false, 128, true, true, true, 200, true); got != "scan_building" {
		t.Fatalf("bodies at tip must not block history with connect_lag, got %q", got)
	}
	if got := HistoryDeferReason(false, 128, false, false, false, 0, false); got != "connect_lag" {
		t.Fatalf("lag=%q", got)
	}
	if got := HistoryDeferReason(false, 0, true, true, true, 200, false); got != "scan_building" {
		t.Fatalf("scan=%q", got)
	}
	if got := HistoryDeferReason(false, 0, true, true, true, 8, false); got != "" {
		t.Fatalf("few utxos=%q", got)
	}
}
