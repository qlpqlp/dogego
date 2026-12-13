// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"path/filepath"
	"testing"
)

// Test-only fixtures: synthetic outpoints and scripts exercise the compact coin
// map (inline vs long scriptPubKey, coinbase flag, snapshot round trip).
func TestUtxoCacheCompactInlineAndLongScripts(t *testing.T) {
	u := NewUtxoCache()
	var h1, h2 [32]byte
	h1[0] = 1
	h2[0] = 2
	p2pkh := append([]byte{0x76, 0xa9, 0x14}, bytes.Repeat([]byte{0xab}, 20)...)
	p2pkh = append(p2pkh, 0x88, 0xac)
	long := bytes.Repeat([]byte{0x51}, utxoInlineScript+27) // bare multisig-sized
	u.AddUtxoForTest(outpointKey(h1, 0), UtxoEntry{Value: 5, Height: 7, Coinbase: true, PkScript: p2pkh})
	u.AddUtxoForTest(outpointKey(h2, 3), UtxoEntry{Value: 9, Height: 8, PkScript: long})

	e, ok := u.LookupOutpoint(h1, 0)
	if !ok || e.Value != 5 || e.Height != 7 || !e.Coinbase || !bytes.Equal(e.PkScript, p2pkh) {
		t.Fatalf("inline entry mismatch: %+v ok=%v", e, ok)
	}
	// Returned script must be a copy: mutating it must not touch the cache.
	e.PkScript[0] = 0xff
	if e2, _ := u.LookupOutpoint(h1, 0); e2.PkScript[0] != 0x76 {
		t.Fatal("LookupOutpoint leaked internal storage")
	}
	e, ok = u.LookupOutpoint(h2, 3)
	if !ok || e.Value != 9 || e.Coinbase || !bytes.Equal(e.PkScript, long) {
		t.Fatalf("long entry mismatch: %+v ok=%v", e, ok)
	}
	if len(u.longPk) != 1 {
		t.Fatalf("longPk=%d want 1", len(u.longPk))
	}
	ht, cb, val, pk, ok := u.UnspentEntry(h2, 3)
	if !ok || ht != 8 || cb || val != 9 || !bytes.Equal(pk, long) {
		t.Fatal("UnspentEntry long mismatch")
	}

	// Replace the long coin by an inline one: side map entry must go away.
	u.AddUtxoForTest(outpointKey(h2, 3), UtxoEntry{Value: 1, Height: 9, PkScript: p2pkh})
	if len(u.longPk) != 0 {
		t.Fatalf("longPk=%d want 0 after inline overwrite", len(u.longPk))
	}
	u.AddUtxoForTest(outpointKey(h2, 3), UtxoEntry{Value: 1, Height: 9, PkScript: long})
	u.lock()
	u.deleteLocked(outpointKey(h2, 3))
	u.unlock()
	if _, ok := u.LookupOutpoint(h2, 3); ok || len(u.longPk) != 0 || u.Count() != 1 {
		t.Fatal("deleteLocked must drop coin and side-map script")
	}
	if u.ApproxMemoryBytes() <= 0 {
		t.Fatal("ApproxMemoryBytes must be positive")
	}
}

func TestUtxoCacheCompactSnapshotRoundTrip(t *testing.T) {
	u := NewUtxoCache()
	u.SetTipHeightForTest(1234)
	long := bytes.Repeat([]byte{0x52}, 70)
	for i := 0; i < 500; i++ {
		var h [32]byte
		h[0] = byte(i)
		h[1] = byte(i >> 8)
		pk := []byte{0x76, 0xa9, 0x14, byte(i), 0x88, 0xac}
		if i%50 == 0 {
			pk = long
		}
		u.AddUtxoForTest(outpointKey(h, uint32(i%4)), UtxoEntry{Value: int64(i) * 3, Height: int64(i), Coinbase: i%7 == 0, PkScript: pk})
	}
	path := filepath.Join(t.TempDir(), "utxo.cache")
	if err := u.SaveSnapshot(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadUtxoSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.TipHeight() != 1234 || got.Count() != 500 {
		t.Fatalf("tip=%d count=%d", got.TipHeight(), got.Count())
	}
	rowsA := u.DumpRows()
	rowsB := got.DumpRows()
	if len(rowsA) != len(rowsB) {
		t.Fatalf("rows %d vs %d", len(rowsA), len(rowsB))
	}
	for i := range rowsA {
		a, b := rowsA[i], rowsB[i]
		if a.TxID != b.TxID || a.Vout != b.Vout || a.Value != b.Value || a.Height != b.Height || !bytes.Equal(a.PkScript, b.PkScript) {
			t.Fatalf("row %d differs: %+v vs %+v", i, a, b)
		}
	}
	ea, _ := u.LookupOutpoint([32]byte{}, 0)
	eb, _ := got.LookupOutpoint([32]byte{}, 0)
	if ea.Coinbase != eb.Coinbase || !ea.Coinbase {
		t.Fatal("coinbase flag lost in snapshot")
	}
	if got.SerializedHashLE([32]byte{}) != u.SerializedHashLE([32]byte{}) {
		t.Fatal("hash_serialized differs after round trip")
	}
}
