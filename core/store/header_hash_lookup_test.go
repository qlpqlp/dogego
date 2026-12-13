// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"testing"

	"dogego/pow"
)

func TestHeightByBlockHashLENearTipDoesNotNeedFullJournal(t *testing.T) {
	const n = 8_000
	j := benchHeaderChain(t, n)
	tip, err := j.TipHeight()
	if err != nil || tip != n {
		t.Fatalf("tip %d err %v want %d", tip, err, n)
	}
	tip80, err := j.ReadHeaderAt(tip)
	if err != nil {
		t.Fatal(err)
	}
	tipHash := pow.BlockHashLE(tip80)
	got, err := j.HeightByBlockHashLE(tipHash)
	if err != nil || got != tip {
		t.Fatalf("tip hash height %d err %v want %d", got, err, tip)
	}
	g80, err := j.ReadHeaderAt(0)
	if err != nil {
		t.Fatal(err)
	}
	gHash := pow.BlockHashLE(g80)
	got, err = j.HeightByBlockHashLE(gHash)
	if err != nil || got != 0 {
		t.Fatalf("genesis hash height %d err %v", got, err)
	}
	near := tip - 100
	n80, err := j.ReadHeaderAt(near)
	if err != nil {
		t.Fatal(err)
	}
	got, err = j.HeightByBlockHashLE(pow.BlockHashLE(n80))
	if err != nil || got != near {
		t.Fatalf("near-tip height %d err %v want %d", got, err, near)
	}
	unknown := [32]byte{0xab, 0xcd, 0xef}
	if _, err := j.HeightByBlockHashLE(unknown); err == nil {
		t.Fatal("unknown hash must not scan-invent a height")
	}
	if j.HasHeaderHashNearTip(unknown, 2*HeaderSegmentSize) {
		t.Fatal("unknown inv hash must be treated as not on the local tip")
	}
	if !j.HasHeaderHashNearTip(tipHash, 2*HeaderSegmentSize) {
		t.Fatal("tip hash must be known near tip")
	}
	display := pow.BlockHashHex(tip80)
	got, err = j.HeightByDisplayHash(display)
	if err != nil || got != tip {
		t.Fatalf("display hash height %d err %v want %d", got, err, tip)
	}
}
