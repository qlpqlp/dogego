// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWalletSendErrorResponseImmatureOnly(t *testing.T) {
	cfg, _, spk := testWalletFastSetup(t)
	// tip 300; height 100 → 201 conf < 240 maturity → immature coinbase only.
	addWalletFastUtxo(cfg.UtxoCache(), 1, 0, 10_000_000_000, 100, spk)
	out := walletSendErrorResponse(-6, "Insufficient funds", cfg)
	if out["immature_only"] != true {
		t.Fatalf("expected immature_only: %#v", out)
	}
	hint, _ := out["fee_hint"].(string)
	if hint == "" || strings.Contains(hint, "Raise the fee rate") {
		t.Fatalf("unexpected fee-style hint: %q", hint)
	}
	if !strings.Contains(hint, "240 blocks") {
		t.Fatalf("hint should mention maturity: %q", hint)
	}
}

func TestWalletSendErrorResponseFeeHint(t *testing.T) {
	out := walletSendErrorResponseRate(-26, "mempool min fee not met", StartConfig{}, 0.01)
	if out["fee_hint"] == nil || out["suggested_fee_rate"] == nil {
		t.Fatalf("missing fee guidance: %#v", out)
	}
	if out["estimated_fee_doge"].(float64) <= 0 {
		t.Fatalf("estimated_fee_doge=%v", out["estimated_fee_doge"])
	}
	if r := out["suggested_fee_rate"].(float64); r <= 0.01 {
		t.Fatalf("suggested rate %v must exceed the attempted 0.01", r)
	}
	if hint := out["fee_hint"].(string); !strings.Contains(hint, "mempool min fee not met") {
		t.Fatalf("hint must keep the reject reason: %q", hint)
	}
}

func TestWalletSendErrorResponseInsufficientFundsNoRaise(t *testing.T) {
	out := walletSendErrorResponse(-6, "Insufficient funds", StartConfig{})
	if _, ok := out["suggested_fee_rate"]; ok {
		t.Fatalf("insufficient funds must not suggest a higher fee: %#v", out)
	}
	if hint, _ := out["fee_hint"].(string); strings.Contains(hint, "Raise the fee rate") {
		t.Fatalf("unexpected raise hint: %q", hint)
	}
}

func TestWalletSendErrorResponseNonFeeRejectKeepsMessage(t *testing.T) {
	for _, msg := range []string{"absurdly-high-fee", "txn-mempool-conflict", "node still syncing"} {
		out := walletSendErrorResponse(-26, msg, StartConfig{})
		if _, ok := out["fee_hint"]; ok {
			t.Fatalf("%q must not get a fee hint: %#v", msg, out)
		}
	}
}

func TestWalletFeePolicyCheckSendRate(t *testing.T) {
	p := walletFeePolicyFor(StartConfig{})
	if msg := p.checkSendRate(0.0001); msg == "" {
		t.Fatal("0.0001 DOGE/kB is below the 0.001 DOGE/kB network minimum and must be refused")
	}
	if msg := p.checkSendRate(0.001); msg != "" {
		t.Fatalf("0.001 DOGE/kB is the network minimum and must be allowed: %s", msg)
	}
	if msg := p.checkSendRate(0.01); msg != "" {
		t.Fatalf("0.01 DOGE/kB refused: %s", msg)
	}
	if msg := p.checkSendRate(5); msg == "" {
		t.Fatal("5 DOGE/kB is above the wallet maximum and must be refused")
	}
	if got := p.snap(1_234_567); got%p.incremental != 0 || got < 1_234_567 {
		t.Fatalf("snap=%d not rounded up to step %d", got, p.incremental)
	}
}

func TestWalletFeeOptionsTiersOrdered(t *testing.T) {
	opts := walletFeeOptions(StartConfig{})
	tiers := opts["tiers"].([]map[string]interface{})
	if len(tiers) != 3 {
		t.Fatalf("tiers=%d want 3", len(tiers))
	}
	min := opts["min_fee_rate"].(float64)
	prev := 0.0
	for _, tier := range tiers {
		r := tier["fee_rate"].(float64)
		if r < min || r < prev {
			t.Fatalf("tier %v rate %v out of order (min %v prev %v)", tier["id"], r, min, prev)
		}
		prev = r
	}
	if tiers[0]["fee_rate"].(float64) == tiers[2]["fee_rate"].(float64) {
		t.Fatalf("slow and fast must differ: %#v", tiers)
	}
	want := []float64{0.001, 0.01, 0.1}
	for i, doge := range want {
		got, _ := tiers[i]["fee_doge"].(float64)
		if math.Abs(got-doge) > 1e-8 {
			t.Fatalf("tier %v fee_doge=%v want %v", tiers[i]["id"], got, doge)
		}
	}
}

func TestWalletSendHTTPRejectsLowFeeRate(t *testing.T) {
	cfg, addr, _ := testWalletFastSetup(t)
	called := false
	bridge := &WalletSendBridge{}
	bridge.SetDetailed(func(string, float64, map[string]interface{}) (WalletSendDetailed, int, string) {
		called = true
		return WalletSendDetailed{Txid: "ab", Status: "mempool"}, 0, ""
	})
	cfg.WalletSend = bridge
	mux := http.NewServeMux()
	registerWalletSendRoute(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	body := `{"address":"` + addr + `","amount":1.0,"fee_rate":0.0001}`
	resp, err := http.Post(srv.URL+"/api/wallet/send", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || called {
		t.Fatalf("status=%d called=%v; want 400 without signing", resp.StatusCode, called)
	}
}

func TestWalletSendErrorResponseNonFee(t *testing.T) {
	out := walletSendErrorResponse(-13, "wallet locked", StartConfig{})
	if _, ok := out["fee_hint"]; ok {
		t.Fatalf("unexpected fee_hint: %#v", out)
	}
}

func TestWalletSendHTTPInsufficientFundsFeeHint(t *testing.T) {
	cfg, addr, _ := testWalletFastSetup(t)
	bridge := &WalletSendBridge{}
	bridge.Set(func(string, float64, map[string]interface{}) (string, int, string) {
		return "", -6, "Insufficient funds"
	})
	cfg.WalletSend = bridge
	mux := http.NewServeMux()
	registerWalletSendRoute(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	body := `{"address":"` + addr + `","amount":1.0}`
	resp, err := http.Post(srv.URL+"/api/wallet/send", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", resp.StatusCode)
	}
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["fee_hint"] == nil {
		t.Fatalf("missing guidance: %#v", out)
	}
	if out["code"].(float64) != -6 {
		t.Fatalf("code=%v want -6", out["code"])
	}
}

func TestWalletSendHTTPResponsePQMeta(t *testing.T) {
	cfg, addr, _ := testWalletFastSetup(t)
	txid, hx := testPQSendTxHex(t)
	bridge := &WalletSendBridge{}
	bridge.SetDetailed(func(string, float64, map[string]interface{}) (WalletSendDetailed, int, string) {
		return WalletSendDetailed{Txid: txid, Hex: hx, Status: "mempool"}, 0, ""
	})
	cfg.WalletSend = bridge
	mux := http.NewServeMux()
	registerWalletSendRoute(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	body := `{"address":"` + addr + `","amount":1.0}`
	resp, err := http.Post(srv.URL+"/api/wallet/send", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["tx_kind"] != "sent_pq" {
		t.Fatalf("tx_kind %#v want sent_pq", out["tx_kind"])
	}
	if out["pq_tag"] == nil || out["pq_tag"] == "" {
		t.Fatalf("missing pq_tag: %#v", out)
	}
}

func TestWalletSendHTTPPQModeNoneSkipsCommitment(t *testing.T) {
	cfg, addr, _ := testWalletFastSetup(t)
	var gotOpts map[string]interface{}
	bridge := &WalletSendBridge{}
	bridge.SetDetailed(func(_ string, _ float64, opts map[string]interface{}) (WalletSendDetailed, int, string) {
		gotOpts = opts
		return WalletSendDetailed{Txid: "ab", Status: "mempool"}, 0, ""
	})
	cfg.WalletSend = bridge
	mux := http.NewServeMux()
	registerWalletSendRoute(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	body := `{"address":"` + addr + `","amount":1.0,"pq_mode":"none","pq_commitment":"` + strings.Repeat("ab", 32) + `"}`
	resp, err := http.Post(srv.URL+"/api/wallet/send", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	if v, _ := gotOpts["skip_pq_commitment"].(bool); !v {
		t.Fatalf("pq_mode none must set skip_pq_commitment: %#v", gotOpts)
	}
	if _, ok := gotOpts["pqcommit"]; ok {
		t.Fatalf("pq_mode none must drop a manual commitment: %#v", gotOpts)
	}
}
