// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestSoloMiningTipReadyHeaderCatchUp(t *testing.T) {
	o := SoloMinerOpts{
		HeaderCatchUp: func() bool { return true },
	}
	ready, reason := SoloMiningTipReady(o)
	if ready {
		t.Fatal("expected not ready while headers trail the network")
	}
	if reason != soloMiningWaitHeaders {
		t.Fatalf("reason=%q", reason)
	}
	o.FounderSolo = func() bool { return true }
	ready, _ = SoloMiningTipReady(o)
	if !ready {
		t.Fatal("reboot-testnet founder may mine a complete local chain")
	}
}

func TestSoloMiningTipReadyBodiesBehind(t *testing.T) {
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
	ready, reason := SoloMiningTipReady(SoloMinerOpts{BlockStore: bs, FounderSolo: func() bool { return true }})
	if !ready {
		t.Fatalf("one block of body lag may mine, reason=%q", reason)
	}
	prev := h1
	for i := 0; i < 8; i++ {
		next := append([]byte{}, prev...)
		ph := pow.BlockHashLE(prev)
		copy(next[4:36], ph[:])
		next[76] = byte(i + 1)
		if err := j.AppendHeaders([][]byte{next}); err != nil {
			t.Fatal(err)
		}
		prev = next
	}
	ready, reason = SoloMiningTipReady(SoloMinerOpts{BlockStore: bs, FounderSolo: func() bool { return true }})
	if ready {
		t.Fatal("expected not ready while bodies lag headers by more than a few blocks")
	}
	if reason != soloMiningWaitBodies {
		t.Fatalf("reason=%q", reason)
	}
}

func TestSoloMiningTipReadyChainAtTipIgnoresStaleBodyCursor(t *testing.T) {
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
	prev := append([]byte(nil), g80[:]...)
	for i := 0; i < 20; i++ {
		next := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(next[4:36], ph[:])
		next[76] = byte(i + 1)
		if err := j.AppendHeaders([][]byte{next}); err != nil {
			t.Fatal(err)
		}
		prev = next
	}
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(tip)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, utxo)
	bs.SoftSeedContiguousFromCheckpoint(0)
	ready, reason := SoloMiningTipReady(SoloMinerOpts{BlockStore: bs})
	if !ready {
		t.Fatalf("connected tip may mine while the body cursor lags, reason=%q", reason)
	}
}

func TestSoloMiningTipReadyConnectLag(t *testing.T) {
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
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(0)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, utxo)
	bs.SoftSeedContiguousFromCheckpoint(1)
	ready, reason := SoloMiningTipReady(SoloMinerOpts{BlockStore: bs, FounderSolo: func() bool { return true }})
	if !ready {
		t.Fatalf("one block of connect lag may mine, reason=%q", reason)
	}
	prev := h1
	for i := 0; i < 8; i++ {
		next := append([]byte{}, prev...)
		ph := pow.BlockHashLE(prev)
		copy(next[4:36], ph[:])
		next[76] = byte(i + 1)
		if err := j.AppendHeaders([][]byte{next}); err != nil {
			t.Fatal(err)
		}
		prev = next
	}
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	// Test-only stored headers so coverage stays at the header tip. The hold
	// under test is chain verification, not a missing download.
	for _, h := range []int64{tip - 1, tip} {
		hdr, err := j.ReadHeaderAt(h)
		if err != nil {
			t.Fatal(err)
		}
		if len(hdr) > 80 {
			hdr = hdr[:80]
		}
		body := append([]byte(nil), hdr...)
		if err := rs.PutValidated(pow.BlockHashLE(body), body); err != nil {
			t.Fatal(err)
		}
	}
	bs.SoftSeedContiguousFromCheckpoint(tip)
	bs.NoteTrustedContiguousFloor(tip)
	ready, reason = SoloMiningTipReady(SoloMinerOpts{BlockStore: bs, FounderSolo: func() bool { return true }})
	if ready {
		t.Fatal("expected not ready while chainActive lags the header tip")
	}
	if reason != soloMiningWaitConnect {
		t.Fatalf("reason=%q", reason)
	}
}
