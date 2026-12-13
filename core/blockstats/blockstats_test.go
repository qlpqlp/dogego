// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package blockstats

import (
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

// Test-only fixture: a single-block chain (genesis header + minimal body) is
// enough to exercise build, persistence and reload of the ring.
func TestIndexerBuildsPersistsAndReloads(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/headers.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	x, err := Open(dir, j, raw, p)
	if err != nil {
		t.Fatal(err)
	}
	// Body not stored yet: nothing indexed.
	if n := x.Step(nil); n != 0 {
		t.Fatalf("step before body: wrote %d", n)
	}
	if err := raw.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	if n := x.Step(nil); n != 1 {
		t.Fatalf("step after body: wrote %d want 1", n)
	}
	r, ok := x.Get(0)
	if !ok || r.NTx != 1 || r.Size != uint32(len(genesisRaw)) || r.Height != 0 {
		t.Fatalf("record %+v ok=%v", r, ok)
	}
	have, window, tip := x.Coverage()
	if have != 1 || window != 1 || tip != 0 {
		t.Fatalf("coverage have=%d window=%d tip=%d", have, window, tip)
	}
	s := x.Summary(time.Now(), Options{Days: 3, HourlyDays: 1, PoolDays: 30, Recent: 5})
	if s.Have != 1 || len(s.Recent) != 1 || s.Recent[0].Height != 0 || len(s.Days) != 3 || len(s.Hours) != 24 {
		t.Fatalf("summary %+v", s)
	}
	if len(s.Pools) != 1 || s.Pools[0].Blocks != 1 {
		t.Fatalf("pools %+v", s.Pools)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen: the record survives on disk.
	x2, err := Open(dir, j, raw, p)
	if err != nil {
		t.Fatal(err)
	}
	defer x2.Close()
	if r2, ok := x2.Get(0); !ok || r2 != r {
		t.Fatalf("reloaded %+v ok=%v want %+v", r2, ok, r)
	}
}

func TestBandFor(t *testing.T) {
	cases := map[int64]int{0: 0, 5e7: 0, 1e8: 1, 99e8: 2, 999e8: 3, 1000e8: 4, 1e14: 7}
	for koinu, want := range cases {
		if got := bandFor(koinu); got != want {
			t.Fatalf("bandFor(%d)=%d want %d", koinu, got, want)
		}
	}
}
