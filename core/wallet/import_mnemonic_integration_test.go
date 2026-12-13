// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"strings"
	"testing"

	"dogego/chain"
)

func TestRestoreFromMnemonicDeterministicAddress(t *testing.T) {
	dir := t.TempDir()
	pass := byte(0x42)
	w, err := LoadOrCreate(dir+"/wallet.json", pass)
	if err != nil {
		t.Fatal(err)
	}
	defer w.CloseTxDB()
	m := strings.Repeat("abandon ", 11) + "about"
	orig := w.DefaultAddress()
	addr1, err := w.RestoreFromMnemonic(m, "")
	if err != nil {
		t.Fatal(err)
	}
	if addr1 == "" || addr1 == orig || w.DefaultAddress() != orig {
		t.Fatalf("import addr %s orig %s now %s", addr1, orig, w.DefaultAddress())
	}
	params, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	entries := w.ListAddressEntries(params.PubkeyHashAddrID, params.ScriptHashAddrID)
	found := false
	for _, e := range entries {
		if e.Address == addr1 && e.HDPath != "" && e.IsImported && e.IsHDRoot {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("imported addr %s not in entries", addr1)
	}
	w.CloseTxDB()
	w2, err := LoadOrCreate(dir+"/wallet.json", pass)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.CloseTxDB()
	if w2.DefaultAddress() != orig {
		t.Fatalf("reload addr %s vs %s", w2.DefaultAddress(), orig)
	}
	if _, err := w2.PrivKeyForAddress(addr1); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreFromMnemonicWithPassphrase(t *testing.T) {
	dir := t.TempDir()
	p := byte(0x55)
	w, err := LoadOrCreate(dir+"/wallet.json", p)
	if err != nil {
		t.Fatal(err)
	}
	m := "letter advice cage absurd amount doctor acoustic avoid letter advice cage above"
	orig := w.DefaultAddress()
	addrPass, err := w.RestoreFromMnemonic(m, "hunter2")
	if err != nil {
		t.Fatal(err)
	}
	addrEmpty, err := w.RestoreFromMnemonic(m, "")
	if err != nil {
		t.Fatal(err)
	}
	if addrPass == addrEmpty {
		t.Fatal("passphrase should change derived address")
	}
	if w.DefaultAddress() != orig {
		t.Fatal("mnemonic import replaced the HD wallet")
	}
}

func TestRestoreFromMnemonicMainnetBIP44Path(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(dir+"/wallet.json", p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	m := strings.Repeat("abandon ", 11) + "about"
	orig := w.DefaultAddress()
	addr, err := w.RestoreFromMnemonic(m, "")
	if err != nil {
		t.Fatal(err)
	}
	if w.DefaultAddress() != orig {
		t.Fatal("mnemonic import replaced the HD wallet")
	}
	if len(addr) < 2 || addr[0] != 'D' {
		t.Fatalf("mainnet P2PKH want D… got %q", addr)
	}
	path, chg, ok := w.AddressHDPath(addr)
	if !ok || chg {
		t.Fatalf("path ok=%v chg=%v", ok, chg)
	}
	if path != "m/44'/3'/0'/0/0" {
		t.Fatalf("path %q want m/44'/3'/0'/0/0", path)
	}
	// Same first row as https://github.com/iancoleman/bip39 for coin Dogecoin, BIP44, empty passphrase.
	want, words, err := PreviewMnemonicReceive(m, "", p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	if words != 12 || addr != want {
		t.Fatalf("address %q preview %q words %d", addr, want, words)
	}
	const oldBug = "DKznsfbYgqKSg6FW1wHhAJxwHF6VSDkHGS"
	if addr == oldBug {
		t.Fatal("address still uses the old non-hardened BIP32 step")
	}
	const wantAddr = "DBus3bamQjgJULBJtYXpEzDWQRwF5iwxgC"
	if addr != wantAddr {
		t.Fatalf("address %q want %q", addr, wantAddr)
	}
	spaced, _, err := PreviewMnemonicReceive(strings.ReplaceAll(m, " ", ", "), "", p.PubkeyHashAddrID)
	if err != nil || spaced != addr {
		t.Fatalf("comma phrase %s err %v", spaced, err)
	}
}

func TestRestoreFromMnemonicInvalidChecksum(t *testing.T) {
	dir := t.TempDir()
	w, err := LoadOrCreate(dir+"/wallet.json", byte(0x71))
	if err != nil {
		t.Fatal(err)
	}
	m := strings.Repeat("abandon ", 11) + "ability"
	if _, err := w.RestoreFromMnemonic(m, ""); err == nil {
		t.Fatal("expected checksum error")
	}
}
