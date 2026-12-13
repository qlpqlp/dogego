// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"testing"

	"dogego/mempool"
	"dogego/store"
	"dogego/wire"
)

func TestAvailableBalanceDropsMempoolSpend(t *testing.T) {
	cfg, _, spk := testWalletFastSetup(t)
	var prev [32]byte
	prev[0] = 9
	coinID := mempool.TxIDDisplayHex(prev)
	const have int64 = 89_868_000
	const sent int64 = 12_000_000
	const change int64 = 77_768_000
	if err := cfg.ActiveWallet().SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: coinID, Vout: 1, Value: have, Height: 100, PkScript: spk,
	}}); err != nil {
		t.Fatal(err)
	}
	// The coin stays in the wallet index. It is absent from the chainstate
	// lookup used by the old spend matcher, which left the send amount stacked
	// on top of the original balance.
	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: prev, PrevIdx: 1, Sequence: wire.SequenceFinal}},
		Vout: []wire.TxOut{
			{Value: sent, PkScript: []byte{0x51}},
			{Value: change, PkScript: spk},
		},
	}
	raw, err := spend.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	pool := mempool.New(8)
	if err := pool.Add(raw); err != nil {
		t.Fatal(err)
	}
	cfg.Pool = pool

	confirmed, _, n, ok := walletBalanceFromUtxoCache(cfg)
	if !ok {
		t.Fatal("expected balance")
	}
	want := float64(change) / 1e8
	if confirmed != want || n != 1 {
		t.Fatalf("available=%v utxos=%d; want %v and 1 (spent coin must not stay beside its change)", confirmed, n, want)
	}
	if p := walletMempoolReceiveDOGE(cfg); p != 0 {
		t.Fatalf("pending=%v; own change is spendable, not pending", p)
	}
}

func TestIncomingMempoolPaymentIsPendingNotAvailable(t *testing.T) {
	cfg, _, spk := testWalletFastSetup(t)
	var prev [32]byte
	prev[0] = 9
	const have int64 = 10_000_000
	if err := cfg.ActiveWallet().SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: mempool.TxIDDisplayHex(prev), Vout: 1, Value: have, Height: 100, PkScript: spk,
	}}); err != nil {
		t.Fatal(err)
	}
	// Test-only fixture: someone else's unconfirmed payment to this wallet.
	var foreign [32]byte
	foreign[0] = 0x55
	const incoming int64 = 150_000_000
	pay := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: foreign, PrevIdx: 0, Sequence: wire.SequenceFinal}},
		Vout:    []wire.TxOut{{Value: incoming, PkScript: spk}},
	}
	raw, err := pay.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	pool := mempool.New(8)
	if err := pool.Add(raw); err != nil {
		t.Fatal(err)
	}
	cfg.Pool = pool

	confirmed, _, n, ok := walletBalanceFromUtxoCache(cfg)
	if !ok {
		t.Fatal("expected balance")
	}
	if confirmed != float64(have)/1e8 || n != 1 {
		t.Fatalf("available=%v utxos=%d; want %v and 1 (unconfirmed payment is not spendable)", confirmed, n, float64(have)/1e8)
	}
	if p := walletMempoolReceiveDOGE(cfg); p != float64(incoming)/1e8 {
		t.Fatalf("pending=%v want %v", p, float64(incoming)/1e8)
	}
}
