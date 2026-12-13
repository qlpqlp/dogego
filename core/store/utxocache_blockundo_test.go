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

// Test-only fixture chain: block 1 spends the block 0 coinbase, which was flushed
// to disk first so the restore cannot come from a still-cached coin.
func TestBlockUndoDisconnectsWithoutTxIndex(t *testing.T) {
	disk, _, err := OpenUtxoCache(t.TempDir(), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	gen := testChainTxs(t, 0, nil, 0, false)
	if err := disk.ApplyParsedTxs(gen, 0); err != nil {
		t.Fatal(err)
	}
	disk.lock()
	if err := disk.flushLocked(); err != nil {
		disk.unlock()
		t.Fatal(err)
	}
	disk.unlock()
	key := UtxoOutpointKey(gen[0].TxHash(), 0)
	spend := testChainTxs(t, 1, []wire.TxIn{{PrevHash: gen[0].TxHash(), PrevIdx: 0}}, 1, false)
	pre := disk.PrefetchOutpoints([][36]byte{key})
	if err := disk.ApplyParsedTxsPrefetched(spend, 1, pre); err != nil {
		t.Fatal(err)
	}
	if _, ok := disk.LookupOutpoint(gen[0].TxHash(), 0); ok {
		t.Fatal("spent coin still unspent")
	}
	restore, ok := disk.BlockUndoRestore(1, 1)
	if !ok {
		t.Fatal("no block undo for height 1")
	}
	raw, err := wire.SerializeBlock(&wire.ParsedBlock{Txs: spend})
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.DisconnectTipBlocks([][]byte{raw}, 0, restore); err != nil {
		t.Fatal(err)
	}
	if disk.TipHeight() != 0 {
		t.Fatalf("tip %d want 0", disk.TipHeight())
	}
	e, ok := disk.LookupOutpoint(gen[0].TxHash(), 0)
	if !ok || e.Value != gen[0].Vout[0].Value || e.Height != 0 || !e.Coinbase || !bytes.Equal(e.PkScript, gen[0].Vout[0].PkScript) {
		t.Fatalf("restored ok=%v entry=%+v", ok, e)
	}
	if _, ok := disk.LookupOutpoint(spend[1].TxHash(), 0); ok {
		t.Fatal("disconnected output still unspent")
	}
	if _, ok := disk.BlockUndoRestore(1, 1); ok {
		t.Fatal("undo for a disconnected height kept")
	}
}

func TestBlockUndoSkipsBelowFloorAndTrimsWindow(t *testing.T) {
	u := NewUtxoCache()
	u.SetBlockUndoFloor(1)
	if err := u.ApplyParsedTxsPrefetched(testChainTxs(t, 0, nil, 0, false), 0, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := u.BlockUndoRestore(0, 0); ok {
		t.Fatal("recorded undo below floor")
	}
	for h := int64(1); h <= BlockUndoKeep+5; h++ {
		if err := u.ApplyParsedTxsPrefetched(testChainTxs(t, h, nil, 0, false), h, nil); err != nil {
			t.Fatal(err)
		}
	}
	tip := int64(BlockUndoKeep + 5)
	if _, ok := u.BlockUndoRestore(tip-BlockUndoKeep+1, tip); !ok {
		t.Fatal("window lost a recent height")
	}
	if _, ok := u.BlockUndoRestore(tip-BlockUndoKeep, tip); ok {
		t.Fatal("window kept a height older than BlockUndoKeep")
	}
}

// Test-only fixture chain: two blocks are disconnected from undo alone, with no
// block bodies. Block 2 also spends an output created inside block 2, which must
// end up absent, not restored.
func TestDisconnectTipFromUndoNeedsNoBodies(t *testing.T) {
	disk, _, err := OpenUtxoCache(t.TempDir(), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	gen := testChainTxs(t, 0, nil, 0, false)
	if err := disk.ApplyParsedTxs(gen, 0); err != nil {
		t.Fatal(err)
	}
	if err := disk.Flush(); err != nil {
		t.Fatal(err)
	}
	b1 := testChainTxs(t, 1, []wire.TxIn{{PrevHash: gen[0].TxHash(), PrevIdx: 0}}, 2, false)
	if err := disk.ApplyParsedTxs(b1, 1); err != nil {
		t.Fatal(err)
	}
	b2 := testChainTxs(t, 2, []wire.TxIn{{PrevHash: b1[1].TxHash(), PrevIdx: 0}}, 2, false)
	intra := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: b2[1].TxHash(), PrevIdx: 1, Script: []byte{0x51}}},
		Vout:    []wire.TxOut{{Value: 7, PkScript: []byte{0x51, 0x52}}},
	}
	b2 = append(b2, intra)
	if err := disk.ApplyParsedTxs(b2, 2); err != nil {
		t.Fatal(err)
	}
	if err := disk.DisconnectTipFromUndo(0); err != nil {
		t.Fatal(err)
	}
	if disk.TipHeight() != 0 || disk.FlushedTipHeight() != 0 {
		t.Fatalf("tip %d durable %d want 0", disk.TipHeight(), disk.FlushedTipHeight())
	}
	if e, ok := disk.LookupOutpoint(gen[0].TxHash(), 0); !ok || e.Value != gen[0].Vout[0].Value || !e.Coinbase {
		t.Fatalf("block 0 coinbase not restored ok=%v %+v", ok, e)
	}
	for _, tx := range append(append([]*wire.Tx{}, b1...), b2...) {
		for oi := range tx.Vout {
			if _, ok := disk.LookupOutpoint(tx.TxHash(), uint32(oi)); ok {
				t.Fatalf("output %x:%d of a disconnected block still unspent", tx.TxHash(), oi)
			}
		}
	}
	if disk.Count() != 1 {
		t.Fatalf("count %d want 1", disk.Count())
	}
}

func TestDisconnectTipFromUndoRefusesMissingRecord(t *testing.T) {
	u := NewUtxoCache()
	u.SetBlockUndoFloor(2)
	for h := int64(0); h <= 2; h++ {
		if err := u.ApplyParsedTxs(testChainTxs(t, h, nil, 0, false), h); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.DisconnectTipFromUndo(0); err == nil {
		t.Fatal("disconnect without an undo record for height 1 must fail")
	}
	if u.TipHeight() != 2 || u.Count() != 3 {
		t.Fatalf("failed disconnect changed state: tip %d count %d", u.TipHeight(), u.Count())
	}
}
