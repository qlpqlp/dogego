// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/wallet"
)

func TestAttachWalletEncryptionStatus(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	summary := map[string]any{}
	attachWalletEncryptionStatus(summary, w)
	if enc, ok := summary["wallet_encrypted"].(bool); !ok || enc {
		t.Fatalf("plaintext wallet_encrypted=%#v", summary["wallet_encrypted"])
	}
	if unlocked, ok := summary["wallet_unlocked"].(bool); !ok || !unlocked {
		t.Fatalf("plaintext wallet_unlocked=%#v", summary["wallet_unlocked"])
	}
	if _, err := w.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	summary = map[string]any{}
	attachWalletEncryptionStatus(summary, w)
	if enc, ok := summary["wallet_encrypted"].(bool); !ok || !enc {
		t.Fatalf("encrypted wallet_encrypted=%#v", summary["wallet_encrypted"])
	}
	if unlocked, ok := summary["wallet_unlocked"].(bool); !ok || unlocked {
		t.Fatalf("locked wallet_unlocked=%#v", summary["wallet_unlocked"])
	}
}

func TestAttachLiveWalletFieldsKeepsEncryption(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	if _, err := w.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	sum := map[string]any{"tip_height": int64(100), "contiguous_raw_height": int64(100)}
	attachLiveWalletFields(sum, StartConfig{Wallet: w})
	if enc, ok := sum["wallet_encrypted"].(bool); !ok || !enc {
		t.Fatalf("wallet_encrypted=%#v", sum["wallet_encrypted"])
	}
	if sum["wallet_enabled"] != true {
		t.Fatalf("wallet_enabled=%#v", sum["wallet_enabled"])
	}
	if unlocked, _ := sum["wallet_unlocked"].(bool); unlocked {
		t.Fatalf("locked wallet must stay locked: %#v", sum["wallet_unlocked"])
	}
}

func TestAttachLiveWalletFieldsRefreshesReceiveAddress(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	want := w.Address()
	if want == "" {
		t.Fatal("expected wallet address after LoadOrCreate")
	}
	// Simulate IBD live overlay: bootstrap summary had no wallet yet, then Late.Wallet binds.
	sum := map[string]any{
		"wallet_enabled": false,
		"wallet_address": "",
		"ibd_active":     true,
	}
	attachLiveWalletFields(sum, StartConfig{Wallet: w})
	if sum["wallet_enabled"] != true {
		t.Fatalf("wallet_enabled=%#v", sum["wallet_enabled"])
	}
	if got, _ := sum["wallet_address"].(string); got != want {
		t.Fatalf("wallet_address=%q want %q", got, want)
	}
}

func TestAttachLiveWalletFieldsClearsWhenUnloaded(t *testing.T) {
	sum := map[string]any{
		"wallet_enabled": true,
		"wallet_address": "Dlegacy",
	}
	attachLiveWalletFields(sum, StartConfig{})
	if sum["wallet_enabled"] != false {
		t.Fatalf("wallet_enabled=%#v", sum["wallet_enabled"])
	}
	if sum["wallet_address"] != "" {
		t.Fatalf("wallet_address=%#v", sum["wallet_address"])
	}
}

func TestWalletStatusJSONKeypoolFields(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	out := walletStatusJSON(w, "testnet")
	n, ok := out["keypool_size"].(int)
	if !ok || n <= 0 {
		t.Fatalf("keypool_size=%#v", out["keypool_size"])
	}
	if chg, ok := out["change_keypool_size"].(int); !ok || chg <= 0 {
		t.Fatalf("change_keypool_size=%#v", out["change_keypool_size"])
	}
	if hd, ok := out["hd_wallet"].(bool); !ok || !hd {
		t.Fatalf("hd_wallet=%#v", out["hd_wallet"])
	}
}

func TestMergeWalletInfoKeypoolDoesNotOverwriteDisk(t *testing.T) {
	out := map[string]any{
		"pool_core_indices_stored": 2,
		"hd_keypool_core_index":    map[string]int64{"0": 1},
	}
	mergeWalletInfoKeypool(out, map[string]interface{}{
		"pool_core_indices_stored": float64(99),
		"hd_keypool_core_index":    map[string]interface{}{"9": float64(9)},
	})
	if out["pool_core_indices_stored"].(int) != 2 {
		t.Fatalf("overwrote pool_core_indices_stored: %+v", out)
	}
}

func TestWalletAPIEnvelopeIncludesKeypoolFromDisk(t *testing.T) {
	cfg, _, _ := testWalletFastSetup(t)
	out := walletAPIEnvelope(cfg)
	if out["keypool_size"] == nil {
		t.Fatalf("missing keypool_size: %+v", out)
	}
}
