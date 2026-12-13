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

	"dogego/pow"
	"dogego/wire"
)

func TestBlockRecordZstdRoundTrip(t *testing.T) {
	var hash [32]byte
	hash[0] = 0xab
	raw := bytes.Repeat([]byte{0x01}, 4000)
	rec, err := encodeBlockRecord(hash, raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec) >= len(raw)+blockRecordHeaderLen {
		t.Fatalf("expected compression, rec len %d", len(rec))
	}
	got, err := decodeBlockRecord(rec, hash)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatal("payload mismatch after zstd round trip")
	}
}

func TestRawBlockStoreBundledPutGet(t *testing.T) {
	dir := t.TempDir()
	raw, err := OpenRawBlockStoreWithOpts(dir, BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: true})
	if err != nil {
		t.Fatal(err)
	}
	payload, hash := TestMinimalBlock()
	if err := raw.Put(hash, payload); err != nil {
		t.Fatal(err)
	}
	got, err := raw.Get(hash)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("bundled get mismatch")
	}
	got0, err := raw.GetByContiguousHeight(0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got0, payload) {
		t.Fatal("bundled contiguous height 0 mismatch")
	}
	tip, err := raw.ProbeBundledContiguousTip()
	if err != nil || tip != 0 {
		t.Fatalf("probe tip=%d err=%v want 0", tip, err)
	}
	if raw.StorageOpts().Layout != BlockLayoutBundled {
		t.Fatalf("opts %#v", raw.StorageOpts())
	}
}

func TestRawBlockStoreBundledFourSequential(t *testing.T) {
	dir := t.TempDir()
	raw, err := OpenRawBlockStoreWithOpts(dir, BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: false})
	if err != nil {
		t.Fatal(err)
	}
	payload, id := TestMinimalBlock()
	if err := raw.Put(id, payload); err != nil {
		t.Fatal(err)
	}
	prev := append([]byte(nil), payload[:80]...)
	for i := 1; i <= 3; i++ {
		h80 := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(h80[4:36], ph[:])
		h80[76] ^= byte(i)
		next := MakeTestBlockRaw(t, h80)
		id := pow.BlockHashLE(next[:80])
		if err := raw.Put(id, next); err != nil {
			t.Fatal(err)
		}
		prev = append([]byte(nil), next[:80]...)
	}
	n, err := raw.Count()
	if err != nil || n != 4 {
		t.Fatalf("count=%d err=%v want 4", n, err)
	}
	tip, err := raw.ProbeBundledContiguousTip()
	if err != nil || tip != 3 {
		t.Fatalf("probe tip=%d err=%v want 3", tip, err)
	}
	for h := int64(0); h <= 3; h++ {
		if _, err := raw.GetByContiguousHeight(h); err != nil {
			t.Fatalf("height %d: %v", h, err)
		}
	}
	// Sequential hash Get must reuse the cached blk*.dat handle.
	prev = append([]byte(nil), payload[:80]...)
	id = pow.BlockHashLE(prev)
	if _, err := raw.Get(id); err != nil {
		t.Fatalf("get height 0: %v", err)
	}
	for i := 1; i <= 3; i++ {
		h80 := append([]byte(nil), prev...)
		ph := pow.BlockHashLE(prev)
		copy(h80[4:36], ph[:])
		h80[76] ^= byte(i)
		next := MakeTestBlockRaw(t, h80)
		id := pow.BlockHashLE(next[:80])
		if _, err := raw.Get(id); err != nil {
			t.Fatalf("get height %d: %v", i, err)
		}
		prev = append([]byte(nil), next[:80]...)
	}
	seq, err := raw.OpenContiguousSeq(0)
	if err != nil {
		t.Fatal(err)
	}
	for h := int64(0); h <= 3; h++ {
		gotH, _, body, err := seq.Next()
		if err != nil {
			t.Fatalf("seq height %d: %v", h, err)
		}
		if gotH != h {
			t.Fatalf("seq height %d want %d", gotH, h)
		}
		if len(body) < 80 {
			t.Fatalf("seq payload short at %d", h)
		}
	}
	seq.Close()
	seq2, err := raw.OpenContiguousSeq(2)
	if err != nil {
		t.Fatal(err)
	}
	if seq2.NextHeight() != 2 {
		t.Fatalf("seq2 NextHeight want 2 got %d", seq2.NextHeight())
	}
	gotH, _, _, err := seq2.Next()
	if err != nil || gotH != 2 {
		t.Fatalf("seq from 2: h=%d err=%v", gotH, err)
	}
	seq2.Close()

	seq3, err := raw.OpenContiguousSeq(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := seq3.SkipTo(3); err != nil {
		t.Fatalf("SkipTo(3): %v", err)
	}
	if seq3.NextHeight() != 3 {
		t.Fatalf("seq3 NextHeight after skip want 3 got %d", seq3.NextHeight())
	}
	gotH3, _, _, err := seq3.Next()
	if err != nil || gotH3 != 3 {
		t.Fatalf("seq from SkipTo(3): h=%d err=%v", gotH3, err)
	}
	seq3.Close()

	seq4, err := raw.OpenContiguousSeq(0)
	if err != nil {
		t.Fatal(err)
	}
	var skipped, kept, calls int
	for {
		_, body, keep, err := seq4.NextSelected(func([32]byte) bool {
			calls++
			return calls%2 == 0
		})
		if err != nil {
			break
		}
		if keep {
			kept++
			if len(body) < 80 {
				t.Fatal("selected body short")
			}
		} else {
			skipped++
		}
	}
	seq4.Close()
	if kept == 0 || skipped == 0 || kept+skipped != 4 {
		t.Fatalf("selected kept=%d skipped=%d", kept, skipped)
	}

	seq5, err := raw.OpenContiguousSeq(0)
	if err != nil {
		t.Fatal(err)
	}
	_, firstHash, _, err := seq5.Next()
	if err != nil {
		t.Fatal(err)
	}
	_, secondHash, _, err := seq5.Next()
	if err != nil {
		t.Fatal(err)
	}
	fn, off, ok := seq5.Position()
	_, thirdHash, _, err := seq5.Next()
	seq5.Close()
	if !ok || err != nil || firstHash == secondHash {
		t.Fatalf("position ok=%v err=%v", ok, err)
	}
	seq6, err := raw.OpenContiguousSeqAtPos(fn, off)
	if err != nil {
		t.Fatal(err)
	}
	_, resumed, _, err := seq6.Next()
	seq6.Close()
	if err != nil || resumed != thirdHash {
		t.Fatalf("resume at file position read %x want %x err=%v", resumed, thirdHash, err)
	}
	raw.Close()
}

func TestRawBlockStorePerFileZstd(t *testing.T) {
	dir := t.TempDir()
	raw, err := OpenRawBlockStoreWithOpts(dir, BlockStorageOpts{Layout: BlockLayoutPerFile, Zstd: true})
	if err != nil {
		t.Fatal(err)
	}
	payload, hash := TestMinimalBlock()
	if err := raw.Put(hash, payload); err != nil {
		t.Fatal(err)
	}
	got, err := raw.Get(hash)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("per-file zstd get mismatch")
	}
}

func TestResolveBlockStorageOptsUpgradePerFileToBundled(t *testing.T) {
	dir := t.TempDir()
	rawDir := filepath.Join(dir, "rawblocks")
	if err := os.MkdirAll(rawDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := saveBlockStorageManifest(rawDir, BlockStorageOpts{Layout: BlockLayoutPerFile, Zstd: false}); err != nil {
		t.Fatal(err)
	}
	rawPer, err := OpenRawBlockStoreWithOpts(dir, BlockStorageOpts{Layout: BlockLayoutPerFile, Zstd: false})
	if err != nil {
		t.Fatal(err)
	}
	legacy, hash := TestMinimalBlock()
	if err := rawPer.Put(hash, legacy); err != nil {
		t.Fatal(err)
	}
	from, to, up := BlockStorageUpgrade(BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: true}, rawDir)
	if !up || from.Layout != BlockLayoutPerFile || to.Layout != BlockLayoutBundled || !to.Zstd {
		t.Fatalf("upgrade detect from=%+v to=%+v up=%v", from, to, up)
	}
	raw, err := OpenRawBlockStoreWithOpts(dir, BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: true})
	if err != nil {
		t.Fatal(err)
	}
	if raw.StorageOpts().Layout != BlockLayoutBundled || !raw.StorageOpts().Zstd {
		t.Fatalf("opts %+v", raw.StorageOpts())
	}
	got, err := raw.Get(hash)
	if err != nil || !bytes.Equal(got, legacy) {
		t.Fatalf("legacy per-file must remain readable after upgrade: err=%v", err)
	}
	// New puts go bundled while legacy hash still resolves.
	h80 := append([]byte(nil), legacy[:80]...)
	ph := pow.BlockHashLE(h80)
	copy(h80[4:36], ph[:])
	h80[76] ^= 0x2a
	next := MakeTestBlockRaw(t, h80)
	id := pow.BlockHashLE(next[:80])
	if err := raw.Put(id, next); err != nil {
		t.Fatal(err)
	}
	if !raw.Has(hash) || !raw.Has(id) {
		t.Fatal("both legacy per-file and new bundled body must Has")
	}
	onDisk, ok := loadBlockStorageManifest(rawDir)
	if !ok || onDisk.Layout != BlockLayoutBundled || !onDisk.Zstd {
		t.Fatalf("manifest after upgrade %+v ok=%v", onDisk, ok)
	}
}

func TestResolveBlockStorageOptsAllowsZstdDisable(t *testing.T) {
	dir := t.TempDir()
	rawDir := filepath.Join(dir, "rawblocks")
	if err := os.MkdirAll(rawDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := saveBlockStorageManifest(rawDir, BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: true}); err != nil {
		t.Fatal(err)
	}
	got := ResolveBlockStorageOpts(BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: false}, rawDir)
	if got.Zstd {
		t.Fatalf("config block_zstd=false must disable new Puts, got %+v", got)
	}
	from, to, up := BlockStorageUpgrade(BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: false}, rawDir)
	if !up || !from.Zstd || to.Zstd || to.Layout != BlockLayoutBundled {
		t.Fatalf("upgrade from=%+v to=%+v up=%v", from, to, up)
	}
}

func TestRawBlockStoreBundledWriteBehind(t *testing.T) {
	dir := t.TempDir()
	raw, err := OpenRawBlockStoreWithOpts(dir, BlockStorageOpts{Layout: BlockLayoutBundled, Zstd: false})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	raw.EnableWriteBehind()
	payload, hash := TestMinimalBlock()
	if err := raw.Put(hash, payload); err != nil {
		t.Fatal(err)
	}
	if !raw.Has(hash) {
		t.Fatal("staged body must Has immediately")
	}
	got, err := raw.Get(hash)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read-through staged: err=%v", err)
	}
	if err := raw.Flush(); err != nil {
		t.Fatal(err)
	}
	got2, err := raw.Get(hash)
	if err != nil || !bytes.Equal(got2, payload) {
		t.Fatalf("after flush: err=%v", err)
	}
}

func TestTxIndexOffsetOnly(t *testing.T) {
	dir := t.TempDir()
	raw, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := OpenTxIndexWithOpts(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	payload, hash := TestMinimalBlock()
	if err := raw.Put(hash, payload); err != nil {
		t.Fatal(err)
	}
	if err := ix.IndexBlock(hash, payload); err != nil {
		t.Fatal(err)
	}
	var txid string
	err = wire.ForEachBlockTx(payload, func(_ uint32, tx *wire.Tx) error {
		txid = txidRPCFileName(tx.TxHash())
		return nil
	})
	if err != nil || txid == "" {
		t.Fatalf("txid: %v", err)
	}
	hit, err := ix.LookupHit(txid)
	if err != nil {
		t.Fatal(err)
	}
	if len(hit.TxRaw) != 0 {
		t.Fatal("expected offset-only index entry")
	}
	loaded, err := LoadIndexedTx(ix, raw, txid)
	if err != nil {
		t.Fatal(err)
	}
	if loaded == nil {
		t.Fatal("nil tx")
	}
}
