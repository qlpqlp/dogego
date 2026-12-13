// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"testing"

	"dogego/mempool"
	"dogego/primitives"
	"dogego/store"
	"dogego/wire"
)

// coinbaseAndPaymentUtxoForTest builds a test-only chainstate holding one coinbase
// output and one ordinary payment, both at vout 0.
func coinbaseAndPaymentUtxoForTest(t *testing.T) (*store.UtxoCache, string, string) {
	t.Helper()
	pk := []byte{0x76, 0xa9, 0x14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 0x88, 0xac}
	coinbase := func(tag byte) *wire.Tx {
		return &wire.Tx{
			Version: 1,
			Vin:     []wire.TxIn{{PrevIdx: 0xffffffff, Sequence: 0xffffffff, Script: []byte{0x01, tag}}},
			Vout:    []wire.TxOut{{Value: 10_000_000_000, PkScript: pk}},
		}
	}
	cb0 := coinbase(0)
	cb1 := coinbase(1)
	pay := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: cb0.TxHash(), PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 9_000_000_000, PkScript: pk}},
	}
	utxo := store.NewUtxoCache()
	if err := utxo.ApplyBlock(&wire.ParsedBlock{Header: primitives.BlockHeader{Version: 1, Timestamp: 1}, Txs: []*wire.Tx{cb0}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := utxo.ApplyBlock(&wire.ParsedBlock{Header: primitives.BlockHeader{Version: 1, Timestamp: 2}, Txs: []*wire.Tx{cb1, pay}}, 1); err != nil {
		t.Fatal(err)
	}
	return utxo, mempool.TxIDDisplayHex(cb1.TxHash()), mempool.TxIDDisplayHex(pay.TxHash())
}

func TestWalletUtxoImmatureCoinbaseUsesChainstateFlag(t *testing.T) {
	utxo, cbTxid, payTxid := coinbaseAndPaymentUtxoForTest(t)
	paths := &DataPaths{Utxo: utxo}
	ix := &store.TxIndex{EmbedTx: false}
	if walletUtxoImmatureCoinbase(paths, store.UtxoDumpRow{TxID: payTxid, Vout: 0}, ix, nil) {
		t.Fatal("ordinary payment at vout 0 must not be treated as coinbase")
	}
	if !walletUtxoImmatureCoinbase(paths, store.UtxoDumpRow{TxID: cbTxid, Vout: 0}, ix, nil) {
		t.Fatal("coinbase output must be treated as coinbase")
	}
}

func TestWalletUtxoImmatureCoinbaseRowFlag(t *testing.T) {
	if !walletUtxoImmatureCoinbase(nil, store.UtxoDumpRow{TxID: "abc", Vout: 3, Coinbase: true}, nil, nil) {
		t.Fatal("row carrying the coinbase flag must be immature")
	}
}

func TestWalletUtxoImmatureCoinbaseCompactIndexNoGuess(t *testing.T) {
	ix := &store.TxIndex{EmbedTx: false}
	if walletUtxoImmatureCoinbase(nil, store.UtxoDumpRow{TxID: "abc", Vout: 0}, ix, nil) {
		t.Fatal("vout 0 alone must not imply coinbase")
	}
}

func TestWalletUtxoImmatureCoinbaseEmbedTxUsesLookup(t *testing.T) {
	ix := &store.TxIndex{EmbedTx: true}
	row := store.UtxoDumpRow{TxID: "missing", Vout: 0}
	if walletUtxoImmatureCoinbase(nil, row, ix, nil) {
		t.Fatal("embed_tx on with no raw store should not guess coinbase")
	}
}
