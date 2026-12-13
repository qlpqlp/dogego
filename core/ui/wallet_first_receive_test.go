// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dogego/mempool"
	"dogego/store"
	"dogego/wire"
)

// testFirstReceivePool is a test-only fixture: one unconfirmed payment to spk.
func testFirstReceivePool(t *testing.T, spk []byte, value int64) (*mempool.Pool, string) {
	t.Helper()
	var prev [32]byte
	prev[0] = 0x77
	pay := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: prev, PrevIdx: 0, Sequence: wire.SequenceFinal}},
		Vout:    []wire.TxOut{{Value: value, PkScript: spk}, {Value: 5_000_000, PkScript: []byte{0x51}}},
	}
	raw, err := pay.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	pool := mempool.New(8)
	if err := pool.Add(raw); err != nil {
		t.Fatal(err)
	}
	return pool, mempool.TxIDDisplayHex(pay.TxHash())
}

func getWalletTxs(t *testing.T, cfg StartConfig, query string) map[string]interface{} {
	t.Helper()
	invalidateWalletUtxoRows()
	mux := http.NewServeMux()
	registerWalletTxsRoutes(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/wallet/txs?" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertSinglePendingReceive(t *testing.T, out map[string]interface{}, txid string, value int64) {
	t.Helper()
	items, _ := out["items"].([]interface{})
	var row map[string]interface{}
	for _, it := range items {
		if m, ok := it.(map[string]interface{}); ok && m["txid"] == txid {
			row = m
		}
	}
	if row == nil {
		t.Fatalf("pending receive %s missing from history: %#v", txid, out)
	}
	if row["category"] != "receive" {
		t.Fatalf("category %#v want receive", row["category"])
	}
	if c, _ := row["confirmations"].(float64); c != 0 {
		t.Fatalf("confirmations %#v want 0", row["confirmations"])
	}
	if a, _ := row["amount"].(float64); a != float64(value)/1e8 {
		t.Fatalf("amount %#v want %v", row["amount"], float64(value)/1e8)
	}
}

func TestWalletTxsListsFirstReceiveWhileInMempool(t *testing.T) {
	cfg, _, spk := testWalletFastSetup(t)
	const value int64 = 10_000_000
	pool, txid := testFirstReceivePool(t, spk, value)
	cfg.Pool = pool

	for _, kind := range []string{"all", "received"} {
		out := getWalletTxs(t, cfg, "limit=10&type="+kind)
		assertSinglePendingReceive(t, out, txid, value)
	}
}

func TestWalletTxsListsPendingReceiveBesideUnscannedCoins(t *testing.T) {
	cfg, _, spk := testWalletFastSetup(t)
	var prev [32]byte
	prev[0] = 0x42
	if err := cfg.ActiveWallet().SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: mempool.TxIDDisplayHex(prev), Vout: 1, Value: 50_000_000, Height: 100, PkScript: spk,
	}}); err != nil {
		t.Fatal(err)
	}
	const value int64 = 10_000_000
	pool, txid := testFirstReceivePool(t, spk, value)
	cfg.Pool = pool

	out := getWalletTxs(t, cfg, "limit=10&type=received")
	assertSinglePendingReceive(t, out, txid, value)
	if n := int(out["total"].(float64)); n != 2 {
		t.Fatalf("total %d want 2 (owned coin plus pending receive)", n)
	}
}
