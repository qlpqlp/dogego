// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/consensus"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// TestTruncateDisconnectsSpendingBlocks checks a short reorg undoes tip blocks in place
// (restoring the coins they spent) and matches a replay of the kept chain, without
// resetting the chainstate to genesis. Blocks are test-only fixtures applied directly
// to the chainstate; they are not consensus-valid.
func TestTruncateDisconnectsSpendingBlocks(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs.EnableTxIndexing(ix, true)
	genID := pow.BlockHashLE(genesisRaw[:80])
	if err := rs.Put(genID, genesisRaw); err != nil {
		t.Fatal(err)
	}

	coinbase := func(height int64) *wire.Tx {
		cb := testCoinbaseTx(t)
		cb.Vin[0].Script = consensus.BIP34HeightPush(height)
		return cb
	}
	spendOf := func(prev *wire.Tx, val int64, tag byte) *wire.Tx {
		return &wire.Tx{
			Version: 1,
			Vin:     []wire.TxIn{{PrevHash: prev.TxHash(), PrevIdx: 0, Sequence: 0xffffffff}},
			Vout:    []wire.TxOut{{Value: val, PkScript: []byte{0x51, tag}}},
		}
	}
	cb1 := coinbase(1)
	s2 := spendOf(cb1, 40e8, 2)
	s3 := spendOf(s2, 30e8, 3)
	blocks := [][]*wire.Tx{
		{cb1},
		{coinbase(2), s2},
		{coinbase(3), s3, spendOf(s3, 20e8, 4)},
		{coinbase(4)},
	}

	utxo := store.NewUtxoCache()
	if err := utxo.ApplyBlockRaw(genesisRaw, 0); err != nil {
		t.Fatal(err)
	}
	bodies := [][]byte{genesisRaw}
	prevID := genID
	for i, txs := range blocks {
		h := int64(i + 1)
		prev, _ := j.ReadHeaderAt(h - 1)
		hdr := append([]byte(nil), prev...)
		copy(hdr[4:36], prevID[:])
		hdr[76] ^= byte(h)
		body := makeTestBlockWithTxs(t, hdr, txs)
		id := pow.BlockHashLE(body[:80])
		if err := j.AppendHeaders([][]byte{append([]byte(nil), body[:80]...)}); err != nil {
			t.Fatal(err)
		}
		if err := rs.Put(id, body); err != nil {
			t.Fatal(err)
		}
		if err := utxo.ApplyBlockRaw(body, h); err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, body)
		prevID = id
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, ix, utxo)

	refAt := func(through int64) *store.UtxoCache {
		t.Helper()
		ref := store.NewUtxoCache()
		for h := int64(0); h <= through; h++ {
			if err := ref.ApplyBlockRaw(bodies[h], h); err != nil {
				t.Fatal(err)
			}
		}
		return ref
	}
	// Without the genesis body a full replay cannot run, so success proves the
	// in-place disconnect handled the reorg.
	if err := rs.Remove(genID); err != nil {
		t.Fatal(err)
	}

	for _, keep := range []int64{3, 1} {
		if err := TruncateChainToHeight(j, nil, bs, keep); err != nil {
			t.Fatalf("truncate to %d: %v", keep, err)
		}
		if utxo.TipHeight() != keep {
			t.Fatalf("utxo tip %d want %d", utxo.TipHeight(), keep)
		}
		if got, want := utxo.SerializedHashAtTip(j), refAt(keep).SerializedHashAtTip(j); got != want {
			t.Fatalf("after truncate %d: hash %s want %s", keep, got, want)
		}
	}
	if _, ok := utxo.LookupOutpoint(cb1.TxHash(), 0); !ok {
		t.Fatal("coin spent by a disconnected block should be restored")
	}
	if _, ok := utxo.LookupOutpoint(s2.TxHash(), 0); ok {
		t.Fatal("output created by a disconnected block should be gone")
	}
}
