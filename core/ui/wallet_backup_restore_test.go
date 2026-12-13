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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dogego/chain"
	"dogego/wallet"
)

func TestWalletBackupRestoreReplacesFile(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	livePath := filepath.Join(dir, "wallet.json")
	w, err := wallet.LoadOrCreate(livePath, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	backup := `{"privkey_hex":"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff","hd_seed_hex":"ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100","family_members":[{"id":"fam1"}],"multisig_wallets":[{"id":"ms1"}]}`
	mux := http.NewServeMux()
	registerWalletBackupRoutes(mux, StartConfig{
		Network: "testnet",
		Wallet:  w,
	}, nil)
	body, _ := json.Marshal(map[string]string{"wallet_json": backup})
	req := httptest.NewRequest(http.MethodPost, "/api/wallet/backup/restore", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("fam1")) || !bytes.Contains(got, []byte("ms1")) {
		t.Fatalf("restored file missing tool records: %s", got)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["restart_required"] != true {
		t.Fatalf("restart_required=%v", out["restart_required"])
	}
	if err := w.SetLabel(w.Address(), "after-restore"); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(livePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("fam1")) || !bytes.Contains(got, []byte("ms1")) {
		t.Fatalf("save after restore rewrote the old wallet: %s", got)
	}
}

func TestWalletBackupRestoreSetsAside2FA(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	livePath := filepath.Join(dir, "wallet.json")
	w, err := wallet.LoadOrCreate(livePath, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	side := filepath.Join(dir, "wallet_2fa.json")
	if err := os.WriteFile(side, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	backup := `{"privkey_hex":"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"}`
	mux := http.NewServeMux()
	registerWalletBackupRoutes(mux, StartConfig{Network: "testnet", Wallet: w}, nil)
	body, _ := json.Marshal(map[string]string{"wallet_json": backup})
	req := httptest.NewRequest(http.MethodPost, "/api/wallet/backup/restore", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(side); !os.IsNotExist(err) {
		t.Fatal("2FA sidecar should be moved off the wallet path")
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	aside, _ := out["twofa_set_aside"].(string)
	if aside == "" {
		t.Fatalf("missing twofa_set_aside: %s", rec.Body.String())
	}
	if _, err := os.Stat(aside); err != nil {
		t.Fatal(err)
	}
}

func TestWalletBackupDownloadNoStore(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	livePath := filepath.Join(dir, "wallet.json")
	w, err := wallet.LoadOrCreate(livePath, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	mux := http.NewServeMux()
	registerWalletBackupRoutes(mux, StartConfig{
		Network: "testnet",
		Wallet:  w,
	}, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/wallet/backup/download", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache-control=%q", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("nosniff=%q", rec.Header().Get("X-Content-Type-Options"))
	}
	disp := rec.Header().Get("Content-Disposition")
	if !strings.Contains(disp, "attachment;") || !strings.Contains(disp, "dogego-wallet-testnet-") {
		t.Fatalf("disposition=%q", disp)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("empty backup")
	}
}
