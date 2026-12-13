// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestContiguousRawHeightDoesNotRescanWhenUnset(t *testing.T) {
	bs := &BlockStoreCtx{contiguousTip: -1}
	if got := bs.ContiguousRawHeight(); got != -1 {
		t.Fatalf("unset tip must stay -1 without disk rescan, got %d", got)
	}
	bs.SoftSeedContiguousFromCheckpoint(42)
	if got := bs.ContiguousRawHeight(); got != 42 {
		t.Fatalf("soft-seed tip=%d want 42", got)
	}
}

func TestBodiesBehindHeadersUsesCachedTipWithoutGenesisStat(t *testing.T) {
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
	// Two headers, no bodies on disk - soft-seed claims coverage through 0.
	h1 := append([]byte{}, g80[:]...)
	prevHash := pow.BlockHashLE(g80[:])
	copy(h1[4:36], prevHash[:])
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, nil)
	bs.SoftSeedContiguousFromCheckpoint(0)
	if !BodiesBehindHeaders(bs) {
		t.Fatal("header tip 1 with contiguous 0 should report bodies behind")
	}
}

func TestRecoverContiguousFromCheckpointSoftSeedsWithoutDiskCheck(t *testing.T) {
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
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, nil)
	bs.contiguousTip = -1
	got, repaired := bs.RecoverContiguousFromCheckpoint(99)
	if repaired {
		t.Fatal("soft-seed resume should not report repaired")
	}
	if got != 99 || bs.ContiguousRawHeight() != 99 {
		t.Fatalf("got=%d tip=%d want 99", got, bs.ContiguousRawHeight())
	}
	// SoftSeed must not stamp TrustedFloor - that froze IBD when tip body was missing.
	if floor := bs.TrustedContiguousFloor(); floor >= 0 {
		t.Fatalf("TrustedFloor=%d want unset (-1) after SoftSeed-only recover", floor)
	}
}

func TestRepairContiguousCheckpointTipWalksBack(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 20)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	for h := int64(1); h <= 10; h++ {
		writeTestCoverageBodyFile(t, j, rs, h)
	}
	hdr11, err := j.ReadHeaderAt(11)
	if err != nil {
		t.Fatal(err)
	}
	id11 := pow.BlockHashLE(hdr11)
	stubPath := filepath.Join(rs.Dir(), hex.EncodeToString(id11[:])+".bin")
	if err := os.WriteFile(stubPath, []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, nil)
	bs.contiguousTip = -1

	got, repaired := bs.RepairContiguousCheckpointTip(11)
	if !repaired {
		t.Fatal("expected repaired=true after torn tip")
	}
	if got != 10 {
		t.Fatalf("got contiguous=%d want 10", got)
	}
	if tip := bs.ContiguousRawHeight(); tip != 10 {
		t.Fatalf("ContiguousRawHeight=%d want 10", tip)
	}
}

func TestRepairContiguousCheckpointTipExactOK(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 5)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	for h := int64(1); h <= 5; h++ {
		writeTestCoverageBodyFile(t, j, rs, h)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, nil)
	bs.contiguousTip = -1
	got, repaired := bs.RepairContiguousCheckpointTip(5)
	if repaired {
		t.Fatal("exact tip should not need repair")
	}
	if got != 5 {
		t.Fatalf("got=%d want 5", got)
	}
}

func TestRepairContiguousCheckpointTipClampsToHeaderTip(t *testing.T) {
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
	appendFakeHeaderChain(t, j, g80[:], 5)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, nil)
	bs.contiguousTip = -1
	got, repaired := bs.RepairContiguousCheckpointTip(6_383_732)
	if repaired {
		t.Fatal("seed above header tip must keep body checkpoint, not clamp/rewrite")
	}
	if got != 6_383_732 {
		t.Fatalf("got=%d want body checkpoint 6383732", got)
	}
	if bs.ContiguousRawHeight() != 6_383_732 {
		t.Fatalf("contiguous=%d want soft-seeded body tip", bs.ContiguousRawHeight())
	}
}
