// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store_test

import (
	"encoding/hex"
	"testing"

	"dogego/mempool"
	"dogego/pow"
	"dogego/primitives"
	"dogego/store"
	"dogego/wire"
)

// Test-only: AfterPut must prune the mempool even when ValidateBlockPayload fails.
func TestBlockPutSidebandPrunesOnInvalidMerkle(t *testing.T) {
	cb := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{}, PrevIdx: 0xffffffff, Sequence: 0xffffffff, Script: []byte{0x01, 0x00}}},
		Vout:    []wire.TxOut{{Value: 50, PkScript: []byte{0x51}}},
	}
	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{9}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: []byte{0x51}}},
	}
	spendRaw, err := spend.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	pool := mempool.New(10)
	if err := pool.Add(spendRaw); err != nil {
		t.Fatal(err)
	}

	hdr := primitives.BlockHeader{
		Version:   1,
		Timestamp: 1747000000,
		Bits:      0x1e0ffff0,
		Nonce:     1,
	}
	// Wrong merkle on purpose so ValidateBlockPayload fails.
	pb := &wire.ParsedBlock{Header: hdr, Txs: []*wire.Tx{cb, spend}}
	body, err := wire.SerializeBlock(pb)
	if err != nil {
		t.Fatal(err)
	}
	h := pow.BlockHashLE(body[:80])
	if err := wire.ValidateBlockPayload(body, h); err == nil {
		t.Fatal("expected merkle validation failure")
	}

	b := &store.BlockPutSideband{Pool: pool}
	b.AfterPut(h, body)

	id := hex.EncodeToString(reverse32(spend.TxHash()))
	if pool.ContainsTxID(id) {
		t.Fatal("AfterPut must prune block txs even when merkle validation fails")
	}
}

func reverse32(h [32]byte) []byte {
	out := make([]byte, 32)
	for i := 0; i < 32; i++ {
		out[i] = h[31-i]
	}
	return out
}
