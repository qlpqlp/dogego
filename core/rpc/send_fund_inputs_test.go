// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/hex"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/primitives"
	"dogego/store"
	"dogego/wallet"
	"dogego/wire"
)

func TestPeelSendCoinControlInputs(t *testing.T) {
	opts := map[string]interface{}{
		"inputs": []map[string]interface{}{{"txid": "aa", "vout": 1}},
	}
	raw, code, msg := peelSendCoinControlInputs(opts, "send")
	if code != 0 {
		t.Fatalf("%d %s", code, msg)
	}
	if string(raw) == "[]" || string(raw) == "null" {
		t.Fatalf("want non-empty inputs, got %s", raw)
	}
	if _, ok := opts["inputs"]; ok {
		t.Fatal("inputs should be peeled from fund opts")
	}
	if opts["add_inputs"] != false {
		t.Fatalf("add_inputs=%v", opts["add_inputs"])
	}
}

func TestWalletFundUnsignedPaymentHonorsInputs(t *testing.T) {
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	dir := t.TempDir()
	w, err := wallet.LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	walletPK := w.P2PKHScript()
	utxo := store.NewUtxoCache()
	// Two wallet coins: pick the smaller one via coin control so auto-select
	// (largest-first) would have chosen the other if inputs were ignored.
	small := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{1}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 5e8, PkScript: walletPK}},
	}
	large := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{2}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 9e8, PkScript: walletPK}},
	}
	pb := &wire.ParsedBlock{Header: primitives.BlockHeader{Version: 1, Timestamp: 1}, Txs: []*wire.Tx{small, large}}
	if err := utxo.ApplyBlock(pb, 0); err != nil {
		t.Fatal(err)
	}
	smallID := txidToRPC(small.TxHash())
	paths := &DataPaths{
		Utxo:              utxo,
		WalletAddress:     func() string { return w.Address() },
		WalletP2PKHScript: func() []byte { return walletPK },
		WalletPeekChangeAddress: func() string { return w.Address() },
	}
	fundedHex, code, msg := walletFundUnsignedPayment(
		"test", paths, nil, nil, nil,
		map[string]float64{w.Address(): 1.0},
		"sendtoaddress",
		map[string]interface{}{
			"inputs": []map[string]interface{}{{"txid": smallID, "vout": 0}},
		},
	)
	if code != 0 {
		t.Fatalf("fund: %d %s", code, msg)
	}
	rawFunded, err := hex.DecodeString(fundedHex)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := wire.DeserializeTx(rawFunded)
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.Vin) != 1 {
		t.Fatalf("want exclusive coin-control vin, got %d", len(tx.Vin))
	}
	wantPrev, _ := decodeRPCPrevHashHex(smallID)
	if tx.Vin[0].PrevHash != wantPrev || tx.Vin[0].PrevIdx != 0 {
		t.Fatalf("funded wrong outpoint: got %x:%d want %s:0", tx.Vin[0].PrevHash[:], tx.Vin[0].PrevIdx, smallID)
	}
}
