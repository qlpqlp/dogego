// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestPreferConnectFrontierMissing(t *testing.T) {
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
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	net := chain.RebootTestnet
	if got := PreferConnectFrontierMissing(j, rs, 4, 1, net); got != 1 {
		t.Fatalf("low=4 connectNext=1 got %d want 1", got)
	}
	if got := PreferConnectFrontierMissing(j, rs, 1, 1, net); got != 1 {
		t.Fatalf("already missing at connectNext got %d want 1", got)
	}
	if got := PreferConnectFrontierMissing(j, rs, 50_000, 1, net); got != 50_000 {
		t.Fatalf("deep body IBD must not collapse getdata to height 1: got %d", got)
	}
}

func TestRealignProbeToConnectFrontier(t *testing.T) {
	dir, err := os.MkdirTemp("", "dogego-realign-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rs.Close() })
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, store.NewUtxoCache())
	var rawFill progressiveRawState
	rawFill.chainDir = dir
	rawFill.nextProbe = 500
	rawFill.realignProbeToConnectFrontier(bs, 0)
	if rawFill.nextProbe != 0 {
		t.Fatalf("nextProbe=%d want 0", rawFill.nextProbe)
	}
}

func TestRealignProbeToConnectFrontierSkipsDeepIBDCollapse(t *testing.T) {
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
	// Build a deep header tip so BodiesBehindHeaders / defer-connect stay true.
	// One batch: 3000 single-header appends (one fsync each) took ~25s.
	prev := append([]byte(nil), genesisRaw[:80]...)
	batch := make([][]byte, 0, 3000)
	for i := 0; i < 3000; i++ {
		h := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(h[4:36], ph[:])
		h[76] ^= byte((i % 250) + 1)
		batch = append(batch, h)
		prev = h
	}
	if err := j.AppendHeaders(batch); err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, store.NewUtxoCache())
	bs.RefreshContiguousTip()
	var rawFill progressiveRawState
	rawFill.chainDir = dir
	rawFill.nextProbe = 50_000
	rawFill.realignProbeToConnectFrontier(bs, 1)
	if rawFill.nextProbe != 50_000 {
		t.Fatalf("deep IBD realign collapsed nextProbe to %d; want 50000", rawFill.nextProbe)
	}
}

func TestRealignProbeRemembersHoleBelowCoverage(t *testing.T) {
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
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	prev := append([]byte(nil), genesisRaw[:80]...)
	for i := 0; i < 4; i++ {
		h := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(h[4:36], ph[:])
		h[76] ^= byte(i + 3)
		if err := j.AppendHeaders([][]byte{h}); err != nil {
			t.Fatal(err)
		}
		prev = h
	}
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, store.NewUtxoCache())
	// Cached coverage already claims the tip. The hole at height 1 must be
	// remembered for a direct getdata. Rewinding nextProbe would skip it.
	bs.SeedContiguousTip(4)
	var rawFill progressiveRawState
	rawFill.chainDir = dir
	rawFill.nextProbe = 4
	rawFill.realignProbeToConnectFrontier(bs, 1)
	if rawFill.nextProbe != 4 {
		t.Fatalf("nextProbe=%d want 4", rawFill.nextProbe)
	}
	if !rawFill.connectGapSet || rawFill.connectGapNeed != 1 {
		t.Fatalf("connect gap set=%v need=%d", rawFill.connectGapSet, rawFill.connectGapNeed)
	}
}

func TestReleaseStaleKeepsConnectGap(t *testing.T) {
	s := &progressiveRawState{
		inFlight:       map[int64][32]byte{5: {}},
		inFlightLane:   map[int64]int{5: 1},
		inFlightAt:     map[int64]time.Time{5: time.Now()},
		connectGapKeep: map[int64]struct{}{5: {}},
	}
	if n := s.releaseStaleInFlightBelowContiguousLocked(100); n != 0 {
		t.Fatalf("freed %d protected height(s)", n)
	}
	if _, ok := s.inFlight[5]; !ok {
		t.Fatal("protected connect-gap height was dropped")
	}
}
