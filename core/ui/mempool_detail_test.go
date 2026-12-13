// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"testing"

	"dogego/config"
	"dogego/consensus"
	"dogego/mempool"
)

func TestMempoolDetailForAPIWithStorePeerFeeFilterDoesNotRaiseLocalMin(t *testing.T) {
	pool := mempool.New(10)
	conf := config.File{}
	peerFF := uint64(consensus.DefaultMinRelayTxFeePerKB * 3)
	out := MempoolDetailForAPIWithStore(pool, 10, conf, nil, nil, nil, nil, nil, peerFF, nil)
	got, _ := out["dogego_peer_feefilter_max_koinu"].(uint64)
	if got != peerFF {
		t.Fatalf("peer feefilter koinu: got %v want %d", out["dogego_peer_feefilter_max_koinu"], peerFF)
	}
	minfee, _ := out["mempoolminfee"].(float64)
	want := float64(consensus.DefaultMinRelayTxFeePerKB) / 1e8
	if minfee > want+1e-12 {
		t.Fatalf("mempoolminfee %v must stay at local floor %v (peer feefilter is per-link)", minfee, want)
	}
}

func TestMempoolDetailIncludesOrphanRows(t *testing.T) {
	pool := mempool.New(10)
	out := MempoolDetailForAPIWithStore(pool, 10, config.File{}, func() int { return 2 }, func() []string { return []string{"aa", "bb"} }, nil, nil, nil, 0, func() map[string]int {
		return map[string]int{"aa": 226, "bb": 192}
	})
	rows, _ := out["transactions"].([]map[string]any)
	if len(rows) != 0 {
		t.Fatalf("expected 0 accepted transactions, got %d", len(rows))
	}
	orphanRows, _ := out["orphan_transactions"].([]map[string]any)
	if len(orphanRows) != 2 {
		t.Fatalf("orphan rows %d, want 2", len(orphanRows))
	}
	if out["dogego_orphan_tx_count"] != 2 {
		t.Fatalf("orphan count %v", out["dogego_orphan_tx_count"])
	}
	if out["dogego_sync_note"] == nil || out["dogego_sync_note"] == "" {
		t.Fatal("expected sync note when only orphans are present")
	}
	var sawAA, sawBB bool
	for _, row := range orphanRows {
		id, _ := row["txid"].(string)
		switch id {
		case "aa":
			sawAA = true
			if row["vsize"] != 226 || row["size"] != 226 {
				t.Fatalf("aa size row=%v", row)
			}
		case "bb":
			sawBB = true
			if row["vsize"] != 192 || row["size"] != 192 {
				t.Fatalf("bb size row=%v", row)
			}
		}
	}
	if !sawAA || !sawBB {
		t.Fatalf("missing sized orphan rows: %+v", orphanRows)
	}
}

func TestPeerFeeFilterMaxKoinuNilSafe(t *testing.T) {
	if peerFeeFilterMaxKoinu(StartConfig{}) != 0 {
		t.Fatal("nil PeerFeeFilterMax should yield 0")
	}
	cfg := StartConfig{PeerFeeFilterMax: func() uint64 { return 42 }}
	if peerFeeFilterMaxKoinu(cfg) != 42 {
		t.Fatal("expected 42")
	}
}
