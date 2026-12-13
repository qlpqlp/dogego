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
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/wallet"
)

func TestWalletValidateAddressAcceptsP2PKHAndP2SH(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	disk, err := wallet.LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disk.Close)
	var h [20]byte
	h[0] = 0xab
	p2sh := chain.Base58CheckEncode(p.ScriptHashAddrID, h[:])
	cfg := StartConfig{Network: "mainnet", Wallet: disk}
	mux := http.NewServeMux()
	registerWalletContactRoutes(mux, cfg, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	bad := getJSON(t, srv.URL+"/api/wallet/validate-address?address=not-a-doge-address")
	if bad["isvalid"] != false {
		t.Fatalf("junk address %#v", bad["isvalid"])
	}
	pkh := getJSON(t, srv.URL+"/api/wallet/validate-address?address="+disk.Address())
	if pkh["isvalid"] != true {
		t.Fatalf("p2pkh %#v", pkh)
	}
	sh := getJSON(t, srv.URL+"/api/wallet/validate-address?address="+p2sh)
	if sh["isvalid"] != true {
		t.Fatalf("p2sh %#v addr %s", sh, p2sh)
	}

	res, err := http.Post(srv.URL+"/api/wallet/contacts", "application/json", bytes.NewBufferString(`{"address":"nope","label":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad contact status %d", res.StatusCode)
	}
	res, err = http.Post(srv.URL+"/api/wallet/contacts", "application/json", bytes.NewBufferString(`{"address":"`+p2sh+`","label":"Time lock"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("save contact status %d", res.StatusCode)
	}
	res, err = http.Get(srv.URL + "/api/wallet/contacts")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var rows []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["label"] != "Time lock" || rows[0]["address"] != p2sh {
		t.Fatalf("contacts %#v", rows)
	}
}

func TestWalletContactsEmptyWhenWalletNotOpen(t *testing.T) {
	mux := http.NewServeMux()
	registerWalletContactRoutes(mux, StartConfig{Network: "mainnet"}, nil)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res, err := http.Get(srv.URL + "/api/wallet/contacts")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	var rows []wallet.SendContact
	if err := json.NewDecoder(res.Body).Decode(&rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows %#v", rows)
	}
}

func getJSON(t *testing.T, url string) map[string]any {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		// contacts GET is an array
		t.Fatal(err)
	}
	return out
}
