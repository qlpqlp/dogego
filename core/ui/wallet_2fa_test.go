// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dogego/chain"
	"dogego/wallet"
	"dogego/wallet/twofa"
)

func postJSONTest(t *testing.T, url string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestWallet2FAWebFlow(t *testing.T) {
	dir := t.TempDir()
	wpath, err := ensureSetupWallet(dir, "testnet")
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(wpath, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.CloseTxDB()
	const pass = "api-2fa-test"
	if _, err := w.Encrypt(pass); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	cfg := StartConfig{Wallet: w, Network: "testnet"}
	registerWalletUnlockRoutes(mux, cfg, nil, nil)
	registerWallet2FARoutes(mux, cfg, nil, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	if st, out := postJSONTest(t, srv.URL+"/api/wallet/2fa/begin", nil); st != http.StatusBadRequest || out["wallet_locked"] != true {
		t.Fatalf("begin while locked: %d %#v", st, out)
	}
	if st, out := postJSONTest(t, srv.URL+"/api/wallet/unlock", map[string]any{"passphrase": pass, "timeout": 0}); st != http.StatusOK {
		t.Fatalf("unlock: %d %#v", st, out)
	}
	st, out := postJSONTest(t, srv.URL+"/api/wallet/2fa/begin", nil)
	secret, _ := out["secret"].(string)
	if st != http.StatusOK || secret == "" || !strings.HasPrefix(out["otpauth_uri"].(string), "otpauth://totp/") {
		t.Fatalf("begin: %d %#v", st, out)
	}
	code, _ := twofa.CodeAt(secret, twofa.Step(time.Now()))
	st, out = postJSONTest(t, srv.URL+"/api/wallet/2fa/confirm", map[string]any{"code": code, "send_threshold": 50})
	codes, _ := out["recovery_codes"].([]any)
	if st != http.StatusOK || len(codes) != twofa.RecoveryCodeCount || out["enabled"] != true {
		t.Fatalf("confirm: %d %#v", st, out)
	}

	rec := httptest.NewRecorder()
	if !walletSend2FAGate(rec, cfg, 50, "") {
		t.Fatal("send at threshold blocked")
	}
	rec = httptest.NewRecorder()
	if walletSend2FAGate(rec, cfg, 50.01, "") {
		t.Fatal("send above threshold allowed without code")
	}
	var gate map[string]any
	_ = json.NewDecoder(rec.Body).Decode(&gate)
	if gate["twofa_required"] != true {
		t.Fatalf("gate response %#v", gate)
	}
	rec = httptest.NewRecorder()
	if !walletSend2FAGate(rec, cfg, 50.01, code) {
		t.Fatalf("send with valid code blocked: %s", rec.Body.String())
	}

	if st, _ := postJSONTest(t, srv.URL+"/api/wallet/lock", nil); st != http.StatusOK {
		t.Fatalf("lock: %d", st)
	}
	st, out = postJSONTest(t, srv.URL+"/api/wallet/unlock", map[string]any{"passphrase": pass, "timeout": 60})
	if st != http.StatusBadRequest || out["twofa_required"] != true {
		t.Fatalf("unlock without otp: %d %#v", st, out)
	}
	st, out = postJSONTest(t, srv.URL+"/api/wallet/unlock", map[string]any{"passphrase": pass, "timeout": 60, "otp": codes[0]})
	if st != http.StatusOK || out["unlocked"] != true || out["twofa_enabled"] != true {
		t.Fatalf("unlock with recovery code: %d %#v", st, out)
	}
	if out["twofa_send_threshold"] != float64(50) {
		t.Fatalf("threshold in unlock response %#v", out["twofa_send_threshold"])
	}
}
