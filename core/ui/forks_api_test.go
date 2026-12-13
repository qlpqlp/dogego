// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package ui

import "testing"

func TestProtocolChangesForTipAuxPoW(t *testing.T) {
	rows := protocolChangesForTip("mainnet", 400000)
	var aux map[string]any
	for _, row := range rows {
		if row["id"] == "auxpow" {
			aux = row
		}
	}
	if aux == nil {
		t.Fatal("missing auxpow")
	}
	if aux["height"] != int64(371337) || aux["kind"] != "hard" || aux["status"] != "in_effect" {
		t.Fatalf("auxpow row %+v", aux)
	}
	var csv map[string]any
	for _, row := range rows {
		if row["id"] == "csv" {
			csv = row
		}
	}
	if csv == nil || csv["status"] != "ahead" {
		t.Fatalf("csv at tip 400000: %+v", csv)
	}
}

func TestClassifyPeerTip(t *testing.T) {
	st, _ := classifyPeerTip(100, "aaa", 100, "bbb")
	if st != "diverged" {
		t.Fatalf("got %s", st)
	}
	st, _ = classifyPeerTip(100, "aaa", 100, "aaa")
	if st != "aligned" {
		t.Fatalf("got %s", st)
	}
	st, _ = classifyPeerTip(100, "aaa", 120, "ccc")
	if st != "ahead" {
		t.Fatalf("got %s", st)
	}
	st, _ = classifyPeerTip(100, "aaa", 80, "")
	if st != "behind" {
		t.Fatalf("got %s", st)
	}
}
