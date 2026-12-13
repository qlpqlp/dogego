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
	"dogego/mempool"
	"dogego/store"
	"dogego/wallet"
	"dogego/wire"
)

func TestFormatNotifyDOGE(t *testing.T) {
	if got := formatNotifyDOGE(150_000_000); got != "1.50 DOGE" {
		t.Fatalf("got %q", got)
	}
	if got := formatNotifyDOGE(3_272_722_258_028); got != "32,727.22258028 DOGE" {
		t.Fatalf("got %q", got)
	}
	if got := formatNotifyDOGE(10_000 * 100_000_000); got != "10,000.00 DOGE" {
		t.Fatalf("got %q", got)
	}
}

func TestWalletTxCreditReceiveCoinbaseAndChange(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	pk := w.P2PKHScript()
	other := []byte{0x51}

	pay := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{1}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 250_000_000, PkScript: pk}, {Value: 1, PkScript: other}},
	}
	got, mined := walletTxCredit(w, pay)
	if got != 250_000_000 || mined != 0 {
		t.Fatalf("receive got %d mined %d", got, mined)
	}

	cb := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevIdx: 0xffffffff, Script: []byte{0x01}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 10_000 * 100_000_000, PkScript: pk}},
	}
	if !consensus.IsCoinbaseTx(cb) {
		t.Fatal("expected coinbase")
	}
	got, mined = walletTxCredit(w, cb)
	if got != 0 || mined != 10_000*100_000_000 {
		t.Fatalf("coinbase got %d mined %d", got, mined)
	}

	fund := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{2}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1_000_000, PkScript: pk}},
	}
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: mempool.TxIDDisplayHex(fund.TxHash()), Vout: 0, Value: 1_000_000, Height: 1,
		PkScript: append([]byte(nil), pk...),
	}}); err != nil {
		t.Fatal(err)
	}
	change := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: fund.TxHash(), PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 900_000, PkScript: pk}},
	}
	got, mined = walletTxCredit(w, change)
	if got != 0 || mined != 0 {
		t.Fatalf("own change announced as income: got %d mined %d", got, mined)
	}
}
