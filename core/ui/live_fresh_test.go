// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/binary"
	"testing"
	"time"

	"dogego/store"
)

func TestFreshenSummaryReplacesFrozenSnapshot(t *testing.T) {
	dir := t.TempDir()
	gen := make([]byte, 80)
	nTime := uint32(time.Now().Unix() - 40)
	binary.LittleEndian.PutUint32(gen[68:72], nTime)
	j, err := store.OpenHeaderChain(dir, gen)
	if err != nil {
		t.Fatal(err)
	}
	next := make([]byte, 80)
	copy(next, gen)
	binary.LittleEndian.PutUint32(next[68:72], nTime+60)
	next[0] = 7
	if err := j.AppendWireHeaderBatch(next); err != nil {
		t.Fatal(err)
	}
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(1)
	sum := map[string]any{
		"tip_height":                   float64(0),
		"header_count":                 float64(1),
		"contiguous_raw_height":        float64(0),
		"dogego_contiguous_raw_height": float64(0),
		"chain_active_height":          float64(0),
		"dogego_header_tip_age_sec":    float64(110),
		"dogego_header_tip_time":       float64(1),
		"blocks_behind_headers":        float64(58),
		"sync_status_line":             "Connecting to peers",
		"dogego_sync_status":           "Connecting to peers",
		"ibd_active":                   true,
		"initialblockdownload":         true,
		"dogego_sync_phase":            "forward_block_ibd",
		"from_disk_snapshot":           true,
		"summary_stale":                true,
	}
	cfg := StartConfig{
		Journal: j,
		UtxoCache: func() *store.UtxoCache {
			return utxo
		},
		ContiguousRawHeight: func() int64 { return 1 },
	}
	freshenSummaryMap(sum, cfg)
	if got, _ := summaryInt64(sum["tip_height"]); got != 1 {
		t.Fatalf("tip=%v want 1", sum["tip_height"])
	}
	if got, _ := summaryInt64(sum["chain_active_height"]); got != 1 {
		t.Fatalf("chain=%v", sum["chain_active_height"])
	}
	if got, _ := summaryInt64(sum["contiguous_raw_height"]); got != 1 {
		t.Fatalf("contiguous=%v", sum["contiguous_raw_height"])
	}
	if sum["sync_status_line"] != "Up to date" {
		t.Fatalf("status=%v age=%v", sum["sync_status_line"], sum["dogego_header_tip_age_sec"])
	}
	if sum["from_disk_snapshot"] != nil || sum["summary_stale"] != nil {
		t.Fatalf("stale flags still set: %#v", sum)
	}
	age, ok := summaryInt64(sum["dogego_header_tip_age_sec"])
	if !ok || age > 120 {
		t.Fatalf("age=%v ok=%v", sum["dogego_header_tip_age_sec"], ok)
	}
}

func TestFreshenSummarySaysHeaderTipIsStale(t *testing.T) {
	dir := t.TempDir()
	gen := make([]byte, 80)
	old := uint32(time.Now().Unix() - 4000)
	binary.LittleEndian.PutUint32(gen[68:72], old)
	j, err := store.OpenHeaderChain(dir, gen)
	if err != nil {
		t.Fatal(err)
	}
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(0)
	sum := map[string]any{
		"tip_height":            float64(0),
		"chain_active_height":   float64(0),
		"contiguous_raw_height": float64(0),
		"sync_status_line":      "Up to date",
	}
	cfg := StartConfig{
		Journal:             j,
		UtxoCache:           func() *store.UtxoCache { return utxo },
		ContiguousRawHeight: func() int64 { return 0 },
	}
	freshenSummaryMap(sum, cfg)
	line, _ := sum["sync_status_line"].(string)
	if line == "Up to date" {
		t.Fatalf("stale header tip reported up to date, age=%v", sum["dogego_header_tip_age_sec"])
	}
}
