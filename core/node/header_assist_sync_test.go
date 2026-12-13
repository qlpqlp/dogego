// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"testing"

	"dogego/pow"
	"dogego/store"
)

func TestShouldParallelHeaderAssist_bodiesBehind(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		prev, _ := j.ReadHeaderAt(int64(i))
		h := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(h[4:36], ph[:])
		h[76] ^= byte(i + 1)
		if err := j.AppendHeaders([][]byte{h}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := &BlockStoreCtx{Journal: j, Raw: rs}
	if shouldParallelHeaderAssist(j, bs, 0) {
		t.Fatal("want no parallel header assist when bodies lag headers below earlyChainSingleWriterMaxTip")
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		prev, _ := j.ReadHeaderAt(int64(i))
		h := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(h[4:36], ph[:])
		h[76] ^= byte(i + 1)
		raw := store.MakeTestBlockRaw(t, h)
		if err := rs.Put(pow.BlockHashLE(h), raw); err != nil {
			t.Fatal(err)
		}
	}
	bs.SeedContiguousTip(5)
	if shouldParallelHeaderAssist(j, bs, 6_000_000) {
		t.Fatal("want no parallel header assist below earlyChainSingleWriterMaxTip")
	}
}

func TestShouldParallelHeaderAssist_deepCatchUpDisabled(t *testing.T) {
	// Unknown historical headers are one dependency chain; racing assist streams
	// only duplicates windows. deepHeaderCatchUp covers tips below the short-stall floor.
	if !deepHeaderCatchUp(earlyChainSingleWriterMaxTip + 1) {
		t.Fatal("expected deep catch-up below headerIBDShortStallThrough")
	}
	if !deepHeaderCatchUp(headerIBDShortStallThrough - 1) {
		t.Fatal("expected deep catch-up just below short-stall floor")
	}
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	// Tip 0 is both early-single-writer and deep catch-up - assist must stay off.
	if shouldParallelHeaderAssist(j, &BlockStoreCtx{Journal: j}, 6_000_000) {
		t.Fatal("deep/early tip must not race parallel header assist")
	}
}
