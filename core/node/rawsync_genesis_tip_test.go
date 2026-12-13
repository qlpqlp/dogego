// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestPrepareAtStartupArmsSyncAtGenesisTip(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	var s progressiveRawState
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Params: p}
	s.PrepareAtStartup(bs)
	// Core LoadGenesisBlock: genesis is written from chainparams, never fetched.
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatalf("chainparams genesis: %v", err)
	}
	if NeedsGenesisBlock(bs) {
		t.Fatal("startup must store the chainparams genesis body")
	}
	if !s.idleFull {
		t.Fatal("header tip 0 with genesis stored has nothing to download")
	}
	if s.nextProbe != 1 {
		t.Fatalf("nextProbe %d want 1", s.nextProbe)
	}
}
