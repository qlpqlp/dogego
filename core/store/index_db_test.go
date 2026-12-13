// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"dogego/wire"
)

func TestTxIndexPebbleRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ix, err := OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	raw, id := TestMinimalBlock()
	if err := ix.IndexBlock(id, raw); err != nil {
		t.Fatal(err)
	}
	tx, _, err := wire.ReadTxAtIndex(raw, 0)
	if err != nil {
		t.Fatal(err)
	}
	hit, err := ix.LookupHit(txidRPCFileName(tx.TxHash()))
	if err != nil {
		t.Fatal(err)
	}
	if hit.BlockHashLE != id || hit.TxIndex != 0 || len(hit.TxRaw) == 0 {
		t.Fatalf("hit %+v", hit)
	}
	n, sz, err := ix.Stats()
	if err != nil || n != 1 || sz <= 36 {
		t.Fatalf("stats n=%d sz=%d err=%v", n, sz, err)
	}
	if err := ix.IndexBlock(id, raw); err != nil {
		t.Fatal(err)
	}
	n2, _, _ := ix.Stats()
	if n2 != 1 {
		t.Fatalf("reindex duplicated entries: %d", n2)
	}
	if err := ix.RemoveBlockTxs(id, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.LookupHit(txidRPCFileName(tx.TxHash())); err == nil {
		t.Fatal("lookup after remove")
	}
}

func TestAddrIndexPebbleIdempotent(t *testing.T) {
	dir := t.TempDir()
	ix, err := OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := OpenAddrIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = addr.Close()
		_ = ix.Close()
	})
	raw, id := TestMinimalBlock()
	addr.SetResolver(ix, nil)
	if err := ix.IndexBlock(id, raw); err != nil {
		t.Fatal(err)
	}
	if err := addr.IndexBlock(id, raw); err != nil {
		t.Fatal(err)
	}
	if err := addr.IndexBlock(id, raw); err != nil {
		t.Fatal(err)
	}
	// Coinbase-only fixture has no P2PKH script; the batch is still idempotent.
}

func TestFilterIndexPebbleRoundTrip(t *testing.T) {
	dir := t.TempDir()
	f, err := OpenBlockFilterIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	var hash [32]byte
	hash[0] = 7
	enc := []byte{1, 2, 3, 4}
	hdr := bytes.Repeat([]byte{0xab}, 32)
	if err := f.Put(hash, enc, hdr); err != nil {
		t.Fatal(err)
	}
	gotEnc, gotHdr, err := f.Get(hash)
	if err != nil || !bytes.Equal(gotEnc, enc) || !bytes.Equal(gotHdr, hdr) {
		t.Fatalf("get enc=%x hdr=%x err=%v", gotEnc, gotHdr, err)
	}
	if !f.Has(hash) {
		t.Fatal("Has")
	}
	n, err := f.Count()
	if err != nil || n != 1 {
		t.Fatalf("count %d err=%v", n, err)
	}
	if err := f.SetIndexedThrough(9); err != nil || f.IndexedThrough() != 9 {
		t.Fatalf("watermark %d err=%v", f.IndexedThrough(), err)
	}
	if err := f.Remove(hash); err != nil {
		t.Fatal(err)
	}
	if f.Has(hash) {
		t.Fatal("has after remove")
	}
}

func TestTxIndexLegacyFileFallback(t *testing.T) {
	dir := t.TempDir()
	ix, err := OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	var block, txid [32]byte
	block[0] = 1
	txid[0] = 2
	name := txidRPCFileName(txid)
	entry := encodeTxIndexEntry(block, 3, nil)
	if err := os.WriteFile(filepath.Join(ix.RootDir(), name), entry, 0o600); err != nil {
		t.Fatal(err)
	}
	hit, err := ix.LookupHit(name)
	if err != nil || hit.BlockHashLE != block || hit.TxIndex != 3 {
		t.Fatalf("fallback %+v err=%v", hit, err)
	}
}
