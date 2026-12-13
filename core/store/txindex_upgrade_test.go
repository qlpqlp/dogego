// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"testing"

	"dogego/pow"
)

func TestUpgradeLegacyTxIndexBatch(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	blockRaw := makeTestBlockRaw(t, g80[:])
	blockHashLE := pow.BlockHashLE(blockRaw[:80])
	raw, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(blockHashLE, blockRaw); err != nil {
		t.Fatal(err)
	}
	ix, err := OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	txid := txidFromTestBlock(blockRaw)
	wireHash, ok := wireHashFromDisplay(txid)
	if !ok {
		t.Fatal("txid")
	}
	legacy := encodeTxIndexEntry(blockHashLE, 0, nil)
	if err := ix.putTxEntryForTest(wireHash, legacy); err != nil {
		t.Fatal(err)
	}
	leg, v2, err := ix.FormatStats()
	if err != nil {
		t.Fatal(err)
	}
	if leg != 1 || v2 != 0 {
		t.Fatalf("before upgrade leg=%d v2=%d", leg, v2)
	}
	n, rem, err := UpgradeLegacyTxIndexBatch(dir, 16)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || rem != 0 {
		t.Fatalf("upgraded=%d remaining=%d", n, rem)
	}
	hit, err := ix.LookupHit(txid)
	if err != nil || len(hit.TxRaw) == 0 {
		t.Fatalf("after upgrade hit=%+v err=%v", hit, err)
	}
}
