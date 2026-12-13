// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/hex"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/mempool"
	"dogego/pow"
	"dogego/primitives"
	"dogego/store"
	"dogego/wire"
)

func TestPruneMempoolAgainstUnconnectedBodies(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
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
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}

	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{7}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: []byte{0x51}}},
	}
	cb1 := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{}, PrevIdx: 0xffffffff, Sequence: 0xffffffff, Script: []byte{0x01}}},
		Vout:    []wire.TxOut{{Value: 50, PkScript: []byte{0x51}}},
	}
	prev := pow.BlockHashLE(genesisRaw[:80])
	merkle := wire.BlockMerkleRoot([]*wire.Tx{cb1, spend})
	h1 := primitives.BlockHeader{
		Version:    1,
		PrevBlock:  prev,
		MerkleRoot: merkle,
		Timestamp:  2,
		Bits:       0x1e0ffff0,
		Nonce:      2,
	}
	body1, err := wire.SerializeBlock(&wire.ParsedBlock{Header: h1, Txs: []*wire.Tx{cb1, spend}})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendHeaders([][]byte{body1[:80]}); err != nil {
		t.Fatal(err)
	}
	id1 := pow.BlockHashLE(body1[:80])
	if err := rs.Put(id1, body1); err != nil {
		t.Fatal(err)
	}

	pool := mempool.New(10)
	spendRaw, _ := spend.Serialize()
	if err := pool.Add(spendRaw); err != nil {
		t.Fatal(err)
	}

	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(0) // chainActive at genesis; height 1 stored but not connected
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, utxo)
	bs.Mempool = pool
	bs.noteBlockStoredAt(0)
	bs.noteBlockStoredAt(1)

	if n := pruneMempoolAgainstUnconnectedBodies(bs, pool); n < 1 {
		t.Fatalf("expected prune of height-1 body, got %d (cont=%d active=%d)", n, bs.ContiguousRawHeight(), utxo.TipHeight())
	}
	id := hex.EncodeToString(rev32(spend.TxHash()))
	if pool.ContainsTxID(id) {
		t.Fatal("tx in unconnected stored body should leave the mempool")
	}
}

func rev32(h [32]byte) []byte {
	out := make([]byte, 32)
	for i := 0; i < 32; i++ {
		out[i] = h[31-i]
	}
	return out
}
