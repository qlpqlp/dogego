// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"testing"

	"dogego/wire"
)

func TestPrefetchOutpointsReadsDiskWithoutCaching(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	txs := testChainTxs(t, 0, nil, 0, false)
	if err := disk.ApplyParsedTxs(txs, 0); err != nil {
		t.Fatal(err)
	}
	disk.lock()
	if err := disk.flushLocked(); err != nil {
		disk.unlock()
		t.Fatal(err)
	}
	disk.unlock()
	key := UtxoOutpointKey(txs[0].TxHash(), 0)
	// Flush keeps the hot coin. Drop it so this test still covers a disk miss.
	disk.mu.Lock()
	delete(disk.coins, key)
	disk.mu.Unlock()
	got := disk.PrefetchOutpoints([][36]byte{key, key})
	e, ok := got[key]
	if !ok || e.Value != txs[0].Vout[0].Value || e.Height != 0 {
		t.Fatalf("prefetch ok=%v entry=%+v", ok, e)
	}
	disk.mu.RLock()
	_, inMap := disk.coins[key]
	disk.mu.RUnlock()
	if inMap {
		t.Fatal("prefetch must leave the disk coin out of the working set")
	}
	var missing [36]byte
	missing[0] = 0xff
	if _, ok := disk.PrefetchOutpoints([][36]byte{missing})[missing]; ok {
		t.Fatal("missing prevout resolved")
	}
}

func TestPrefetchOutpointMetaKeepsScript(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	txs := testChainTxs(t, 0, nil, 0, false)
	if err := disk.ApplyParsedTxs(txs, 0); err != nil {
		t.Fatal(err)
	}
	disk.lock()
	if err := disk.flushLocked(); err != nil {
		disk.unlock()
		t.Fatal(err)
	}
	disk.unlock()
	key := UtxoOutpointKey(txs[0].TxHash(), 0)
	disk.mu.Lock()
	delete(disk.coins, key)
	disk.mu.Unlock()
	got := disk.PrefetchOutpointMeta([][36]byte{key})
	e, ok := got[key]
	if !ok || e.Value != txs[0].Vout[0].Value || e.Height != 0 || !bytes.Equal(e.PkScript, txs[0].Vout[0].PkScript) {
		t.Fatalf("meta ok=%v entry=%+v", ok, e)
	}
}

func TestApplyParsedTxsPrefetchedStagesCleanThenSpends(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	txs := testChainTxs(t, 0, nil, 0, false)
	if err := disk.ApplyParsedTxs(txs, 0); err != nil {
		t.Fatal(err)
	}
	disk.lock()
	if err := disk.flushLocked(); err != nil {
		disk.unlock()
		t.Fatal(err)
	}
	disk.unlock()
	key := UtxoOutpointKey(txs[0].TxHash(), 0)
	pre := disk.PrefetchOutpoints([][36]byte{key})
	if _, ok := pre[key]; !ok {
		t.Fatal("prefetch missed flushed coin")
	}
	// This block does not spend the flushed coin. Staging must leave it clean.
	if err := disk.ApplyParsedTxsPrefetched(testChainTxs(t, 1, nil, 0, false), 1, pre); err != nil {
		t.Fatal(err)
	}
	disk.mu.RLock()
	staged, ok := disk.coins[key]
	disk.mu.RUnlock()
	if !ok || staged.dirty() || staged.spent() || staged.value != txs[0].Vout[0].Value {
		t.Fatalf("clean stage ok=%v dirty=%v spent=%v value=%d", ok, staged.dirty(), staged.spent(), staged.value)
	}
	spend := testChainTxs(t, 2, []wire.TxIn{{PrevHash: txs[0].TxHash(), PrevIdx: 0}}, 1, false)
	if err := disk.ApplyParsedTxsPrefetched(spend, 2, pre); err != nil {
		t.Fatal(err)
	}
	disk.mu.RLock()
	spent, ok := disk.coins[key]
	disk.mu.RUnlock()
	if !ok || !spent.spent() || !spent.dirty() {
		t.Fatalf("spend tombstone ok=%v spent=%v dirty=%v", ok, spent.spent(), spent.dirty())
	}
	// The flush undo must get the prior coin from the tombstone, not a Pebble read.
	pk := txs[0].Vout[0].PkScript
	if spent.flags&utxoCoinFlagDiskImage == 0 || spent.value != txs[0].Vout[0].Value || !bytes.Equal(spent.pk[:spent.pkLen], pk) {
		t.Fatalf("tombstone lacks disk image: flags=%b value=%d pk=%x", spent.flags, spent.value, spent.pk[:spent.pkLen])
	}
}
