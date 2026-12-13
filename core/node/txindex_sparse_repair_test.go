// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/store"
	"dogego/wire"
)

func TestMaybeRepairTxIndexDetectsSparseIndex(t *testing.T) {
	dir := t.TempDir()
	blockRaw, hash := store.TestMinimalBlock()
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), blockRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, raw, ix, store.NewUtxoCache())
	if err := raw.Put(hash, blockRaw); err != nil {
		t.Fatal(err)
	}
	if err := ix.IndexBlock(hash, blockRaw); err != nil {
		t.Fatal(err)
	}
	bs.Utxo.SetTipHeightForTest(0)
	var fundHash [32]byte
	_ = wire.ForEachBlockTx(blockRaw, func(_ uint32, tx *wire.Tx) error {
		fundHash = tx.TxHash()
		return nil
	})
	if err := ix.DeleteIndexedTxForTest(fundHash); err != nil {
		t.Fatal(err)
	}
	_ = ix.SetIndexedThrough(0)
	sparse, err := store.TxIndexSparseThrough(j, raw, ix, p.Net, 0, 1)
	if err != nil || !sparse {
		t.Fatalf("want sparse before repair, sparse=%v err=%v", sparse, err)
	}
	maybeRepairTxIndex(dir, bs, 1)
	sparse, err = store.TxIndexSparseThrough(j, raw, ix, p.Net, 0, 1)
	if err != nil || sparse {
		t.Fatalf("want index complete after repair, sparse=%v err=%v", sparse, err)
	}
}

func TestMaybeRepairTxIndexDefersWhileConnectLags(t *testing.T) {
	dir := t.TempDir()
	blockRaw, hash := store.TestMinimalBlock()
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), blockRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, raw, ix, store.NewUtxoCache())
	if err := raw.Put(hash, blockRaw); err != nil {
		t.Fatal(err)
	}
	if err := ix.IndexBlock(hash, blockRaw); err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, blockRaw[:80], 2000)
	tip, err := j.TipHeight()
	if err != nil {
		t.Fatal(err)
	}
	bs.Utxo.SetTipHeightForTest(0)
	bs.contiguousMu.Lock()
	bs.contiguousTip = tip
	bs.contiguousMu.Unlock()
	var fundHash [32]byte
	_ = wire.ForEachBlockTx(blockRaw, func(_ uint32, tx *wire.Tx) error {
		fundHash = tx.TxHash()
		return nil
	})
	if err := ix.DeleteIndexedTxForTest(fundHash); err != nil {
		t.Fatal(err)
	}
	_ = ix.SetIndexedThrough(0)
	if lag := ConnectCatchUpLag(bs, bs.Utxo); lag <= 512 || !ShouldDeferTxIndexOnPut(bs) {
		t.Fatalf("setup lag=%d cont=%d tip=%d defer=%v", lag, bs.ContiguousRawHeight(), bs.Utxo.TipHeight(), ShouldDeferTxIndexOnPut(bs))
	}
	maybeRepairTxIndex(dir, bs, 1)
	sparse, err := store.TxIndexSparseThrough(j, raw, ix, p.Net, 0, 1)
	if err != nil || !sparse {
		t.Fatalf("repair must wait while chainActive lags, sparse=%v err=%v", sparse, err)
	}
}

// storeTxidFileName mirrors store.txidRPCFileName for test deletes (same package cannot access unexported name).
