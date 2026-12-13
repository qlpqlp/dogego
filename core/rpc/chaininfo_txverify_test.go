// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestTxVerificationProgressMainnet(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	now := uint32(time.Now().Unix())
	binary.LittleEndian.PutUint32(g80[68:72], now)
	j, err := store.OpenHeaderJournal(filepath.Join(t.TempDir(), "h.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	pv, ok := txVerificationProgress("main", j, nil, 0)
	if !ok {
		t.Fatal("expected mainnet tx verification curve")
	}
	if pv <= 0 || pv > 1 {
		t.Fatalf("progress %v", pv)
	}
}

func TestChainTxCountIgnoresLaggingTxIndex(t *testing.T) {
	dir := t.TempDir()
	ix, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	raw := store.MakeTestBlockRaw(t, make([]byte, 80))
	var hash [32]byte
	hash[0] = 9
	if err := ix.IndexBlock(hash, raw); err != nil {
		t.Fatal(err)
	}
	if err := ix.SetIndexedThrough(0); err != nil {
		t.Fatal(err)
	}
	if got := chainTxCountForVerification(nil, ix, 50_000); got != 50_001 {
		t.Fatalf("lagging txindex count=%d want block height+1 (partial index is not nChainTx)", got)
	}
	if err := ix.SetIndexedThrough(50_000); err != nil {
		t.Fatal(err)
	}
	if got := chainTxCountForVerification(nil, ix, 50_000); got != 1 {
		t.Fatalf("caught-up txindex count=%d want 1", got)
	}
}
