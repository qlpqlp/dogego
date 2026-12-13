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

	"dogego/wallet"
)

func TestWalletTxsHTTPSentUsesScannedIndexFastPath(t *testing.T) {
	cfg, _, _ := testWalletFastSetup(t)
	cfg.ActiveWallet().SeedScannedTx([]wallet.ScannedTx{{
		TxID:     "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234",
		Category: "send", Address: "DSendAddr", AmountKoinu: -5_000_000_000,
		FeeKoinu: 100_000_000, BlockHeight: 100,
	}})
	_ = cfg.ActiveWallet().RememberTxHex("abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234", "deadbeef")

	mux := http.NewServeMux()
	registerWalletTxsRoutes(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/wallet/txs?limit=10&type=sent")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if int(out["total"].(float64)) != 1 {
		t.Fatalf("total %#v", out["total"])
	}
	items, ok := out["items"].([]interface{})
	if !ok || len(items) != 1 {
		t.Fatalf("items %#v", out["items"])
	}
	row, ok := items[0].(map[string]interface{})
	if !ok {
		t.Fatalf("row %#v", items[0])
	}
	if row["category"] != "send" {
		t.Fatalf("category %#v", row["category"])
	}
	if _, ok := row["fee"]; !ok {
		t.Fatal("missing fee")
	}
	if _, ok := row["hex"]; !ok {
		t.Fatal("missing hex")
	}
}

func TestWalletTxsHTTPMergedAllFastPath(t *testing.T) {
	cfg, _, spk := testWalletFastSetup(t)
	addWalletFastUtxo(cfg.UtxoCache(), 50, 0, 2_000_000_000, 200, spk)
	cfg.ActiveWallet().SeedScannedTx([]wallet.ScannedTx{
		{
			TxID:     "bbbb1234bbbb1234bbbb1234bbbb1234bbbb1234bbbb1234bbbb1234bbbb1234",
			Category: "receive", Address: cfg.ActiveWallet().Address(), AmountKoinu: 2_000_000_000,
			BlockHeight: 200, Vout: 0,
		},
		{
			TxID:     "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234",
			Category: "send", Address: "DSendAddr", AmountKoinu: -1_000_000_000,
			FeeKoinu: 50_000_000, BlockHeight: 300,
		},
	})

	mux := http.NewServeMux()
	registerWalletTxsRoutes(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/wallet/txs?limit=50&type=all")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if int(out["total"].(float64)) != 2 {
		t.Fatalf("total %#v want 2", out["total"])
	}
	items, ok := out["items"].([]interface{})
	if !ok || len(items) != 2 {
		t.Fatalf("items %#v", out["items"])
	}
	first, _ := items[0].(map[string]interface{})
	if first["category"] != "send" {
		t.Fatalf("first category %#v want send (higher block)", first["category"])
	}
}

func TestWalletTxsHTTPPrefersListPageBridge(t *testing.T) {
	cfg, _, _ := testWalletFastSetup(t)
	cfg.ActiveWallet().SeedScannedTx([]wallet.ScannedTx{{
		TxID:     "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234",
		Category: "send", Address: "DSendAddr", AmountKoinu: -1_000_000_000,
		FeeKoinu: 50_000_000, BlockHeight: 300,
	}})
	bridge := &WalletTxsBridge{}
	bridge.SetPage(func(offset, limit int, q, kind string) WalletTxPageResult {
		return WalletTxPageResult{
			Total: 1, Offset: 0, Limit: 10,
			Items: []interface{}{map[string]interface{}{"txid": "bridge-wins", "category": "receive"}},
		}
	})
	cfg.WalletTxs = bridge

	mux := http.NewServeMux()
	registerWalletTxsRoutes(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/wallet/txs?limit=10&type=all")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	items, ok := out["items"].([]interface{})
	if !ok || len(items) != 1 {
		t.Fatalf("items %#v", out["items"])
	}
	row, _ := items[0].(map[string]interface{})
	if row["txid"] != "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234" {
		t.Fatalf("txid %#v want the scanned wallet row", row["txid"])
	}
}

func TestWalletCollapseDropsChangeReceive(t *testing.T) {
	txid := "7e2f6945eb504b4db3d218c14f11e6cc2de7cc22be58575c3143517e08b24eb8"
	entries := walletCollapseUIEntries([]map[string]interface{}{
		{"category": "receive", "txid": txid, "address": "DChange", "amount": 40.0, "blockheight": int64(10)},
		{"category": "send", "txid": txid, "address": "DPayee", "amount": -10.0, "blockheight": int64(10)},
		{"category": "receive", "txid": "incoming", "address": "DIn", "amount": 1.0, "blockheight": int64(9)},
	})
	if len(entries) != 2 {
		t.Fatalf("entries=%d want 2 (send + real receive)", len(entries))
	}
	for _, e := range entries {
		if e["category"] == "receive" && e["txid"] == txid {
			t.Fatal("change receive must not appear next to its send")
		}
	}
}

func TestWalletTxsHTTPHidesChangeOnSameSend(t *testing.T) {
	cfg, addr, _ := testWalletFastSetup(t)
	txid := "7e2f6945eb504b4db3d218c14f11e6cc2de7cc22be58575c3143517e08b24eb8"
	cfg.ActiveWallet().SeedScannedTx([]wallet.ScannedTx{
		{TxID: txid, Category: "send", Address: "DPayee", AmountKoinu: -1_000_000_000, BlockHeight: 300},
		{TxID: txid, Category: "receive", Address: addr, AmountKoinu: 4_000_000_000, BlockHeight: 300, Vout: 1},
		{TxID: "incoming111incoming111incoming111incoming111incoming111incoming11111", Category: "receive", Address: addr, AmountKoinu: 100_000_000, BlockHeight: 200},
	})

	mux := http.NewServeMux()
	registerWalletTxsRoutes(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/wallet/txs?limit=50&type=all")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if int(out["total"].(float64)) != 2 {
		t.Fatalf("total %#v want 2 (send + incoming, no change)", out["total"])
	}
	items, _ := out["items"].([]interface{})
	for _, item := range items {
		row, _ := item.(map[string]interface{})
		if row["category"] == "receive" && row["txid"] == txid {
			t.Fatalf("change listed as receive: %#v", row)
		}
		if row["category"] == "send" && row["address"] != "DPayee" {
			t.Fatalf("send address %#v want DPayee", row["address"])
		}
	}
}

func TestWalletTxHistoryUsesScannedSendFastPath(t *testing.T) {
	if !walletTxHistoryUsesScannedSendFastPath("sent") {
		t.Fatal("sent")
	}
	if !walletTxHistoryUsesScannedSendFastPath("quantum") {
		t.Fatal("quantum")
	}
	if walletTxHistoryUsesScannedSendFastPath("received") {
		t.Fatal("received")
	}
}
