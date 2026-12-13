// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"path/filepath"
	"strings"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

func TestHeaderRequestAnchorMovedAfterConcurrentAdvance(t *testing.T) {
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
	_, req, err := encodeGetHeadersTipContinuationRequest(j, p)
	if err != nil {
		t.Fatal(err)
	}
	tip0, _ := j.LastTipHash()
	next := append([]byte(nil), g80[:]...)
	copy(next[4:36], tip0[:])
	next[76] ^= 1
	if err := j.AppendWireHeaderBatch(next); err != nil {
		t.Fatal(err)
	}
	if !headerRequestAnchorMoved(j, req) {
		t.Fatal("reply anchored before another writer advanced must be classified as stale")
	}
}

func TestSkipAlreadyKnownUsesRequestLocatorMap(t *testing.T) {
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
	tipHash, _ := j.LastTipHash()
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], tipHash[:])
	h1[76] ^= 1
	if err := j.AppendWireHeaderBatch(h1); err != nil {
		t.Fatal(err)
	}
	h1Hash := pow.BlockHashLE(h1)
	h2 := append([]byte(nil), h1...)
	copy(h2[4:36], h1Hash[:])
	h2[76] ^= 2
	if err := j.AppendWireHeaderBatch(h2); err != nil {
		t.Fatal(err)
	}

	req := &HeaderRequestContext{
		AnchorHeight:  0,
		AnchorHash:    tipHash,
		LocatorHeight: map[[32]byte]int64{tipHash: 0},
	}
	decoded := []wire.DecodedHeader{{Header80: h1}, {Header80: h2}}
	out, err := skipHeadersAlreadyOnActiveChainRequest(j, decoded, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatalf("already-on-chain batch len=%d want 0", len(out))
	}
	tip, _ := j.TipHeight()
	if tip != 2 {
		t.Fatalf("tip=%d want 2 (no rewind on already-known)", tip)
	}
}

func TestPrepareHeadersParentAtTipHeightIsNotSameHeightTruncate(t *testing.T) {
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
	tipHash, _ := j.LastTipHash()
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], tipHash[:])
	h1[76] ^= 1
	if err := j.AppendWireHeaderBatch(h1); err != nil {
		t.Fatal(err)
	}
	// Test-only fixture: a parent id the journal does not hold, mapped to the tip height.
	var stale [32]byte
	stale[0] = 0xab
	child := append([]byte(nil), h1...)
	copy(child[4:36], stale[:])
	req := &HeaderRequestContext{AnchorHeight: 1, LocatorHeight: map[[32]byte]int64{stale: 1}}
	err = prepareHeadersForConnectRequest(j, nil, []wire.DecodedHeader{{Header80: child}}, nil, req)
	if err == nil || !strings.Contains(err.Error(), "retry getheaders") {
		t.Fatalf("err=%v want retry getheaders", err)
	}
	if tip, _ := j.TipHeight(); tip != 1 {
		t.Fatalf("tip=%d want 1", tip)
	}
}

func TestBuildLiveSyncSnapshotAllowsRewind(t *testing.T) {
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(100)
	snap := BuildLiveSyncSnapshot(nil, nil, utxo, nil, func() int64 { return 200 })
	if snap.ContiguousRaw != 200 || snap.ChainActive != 100 || snap.WalletSpendable != -1 {
		t.Fatalf("snap=%+v", snap)
	}
	utxo.SetTipHeightForTest(50)
	snap2 := BuildLiveSyncSnapshot(nil, nil, utxo, nil, func() int64 { return 80 })
	if snap2.ContiguousRaw != 80 || snap2.ChainActive != 50 {
		t.Fatalf("rewind snap=%+v", snap2)
	}
	if snap2.ContiguousRaw >= snap.ContiguousRaw {
		t.Fatal("canonical snapshot must allow tip/contiguous to decrease after rewind")
	}
}
