// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	"dogego/chain"
	"dogego/primitives"
	"dogego/store"
	"dogego/wallet"
	"dogego/wire"
)

func TestFundRawTransactionAutoChangeAddress(t *testing.T) {
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	w, err := wallet.LoadOrCreate(t.TempDir()+"/wallet.json", p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	changeAddr, err := w.NewChangeAddress()
	if err != nil {
		t.Fatal(err)
	}
	_, h160, _ := chain.Base58CheckDecode(w.DefaultAddress())
	pk := append([]byte{0x76, 0xa9, 0x14}, h160[:]...)
	pk = append(pk, 0x88, 0xac)

	utxo := store.NewUtxoCache()
	// Test-only prevout so the funding tx is an ordinary payment, not a coinbase.
	fund := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{1}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 50_000_000_000, PkScript: pk}},
	}
	_ = utxo.ApplyBlock(&wire.ParsedBlock{Header: primitives.BlockHeader{Version: 1, Timestamp: 1}, Txs: []*wire.Tx{fund}}, 0)

	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{},
		Vout:    []wire.TxOut{{Value: 1_000_000_000, PkScript: pk}},
	}
	raw, _ := spend.Serialize()
	hexJ, _ := json.Marshal(hex.EncodeToString(raw))
	optsJ, _ := json.Marshal(map[string]interface{}{})

	paths := &DataPaths{
		Utxo:                  utxo,
		WalletAddress:         func() string { return w.DefaultAddress() },
		WalletSpendScripts:     func() [][]byte { return w.SpendScripts() },
		WalletNewChangeAddress: func() (string, error) { return changeAddr, nil },
	}
	res, code, msg := execFundRawTransaction("testnet", paths, nil, nil, nil, []json.RawMessage{hexJ, optsJ})
	if code != 0 {
		t.Fatalf("fund: %d %s", code, msg)
	}
	m := res.(map[string]interface{})
	if m["changepos"].(int) < 0 {
		t.Fatalf("changepos %#v", m["changepos"])
	}
}
