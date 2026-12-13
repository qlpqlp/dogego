// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/secp256k1"
)

func TestEncryptUnlockLockRoundTrip(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	addr := w.Address()
	msg, err := w.Encrypt("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	if msg == "" {
		t.Fatal("expected encrypt message")
	}
	if !w.IsEncrypted() || w.IsUnlocked() {
		t.Fatalf("encrypted=%v unlocked=%v", w.IsEncrypted(), w.IsUnlocked())
	}
	if _, err := w.WIFExport(p.PrivKeyWIFVersion); err != ErrWalletLocked {
		t.Fatalf("wif: %v", err)
	}
	if err := w.Unlock("hunter2", 120); err != nil {
		t.Fatal(err)
	}
	if !w.IsUnlocked() || w.Address() != addr {
		t.Fatalf("addr %s unlocked=%v", w.Address(), w.IsUnlocked())
	}
	wif, err := w.WIFExport(p.PrivKeyWIFVersion)
	if err != nil || wif == "" {
		t.Fatalf("wif %v", err)
	}
	if err := w.Lock(); err != nil {
		t.Fatal(err)
	}
	w2, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	if !w2.IsEncrypted() || w2.IsUnlocked() {
		t.Fatal("reload should be locked")
	}
	if err := w2.Unlock("hunter2", 0); err != nil {
		t.Fatal(err)
	}
	if w2.Address() != addr {
		t.Fatalf("addr %s != %s", w2.Address(), addr)
	}
}

func TestSaveAfterSpendUnlockClockStillSeals(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	if _, err := w.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := w.Unlock("hunter2", 60); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.unlockUntil = 1
	err = w.saveLocked()
	w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if w.IsUnlocked() {
		t.Fatal("spend clock should stay expired")
	}
	w.Close()
	w2, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	if err := w2.Unlock("hunter2", 0); err != nil {
		t.Fatal(err)
	}
}

func TestHoldImportUnlockIgnoresSpendClock(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	if _, err := w.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := w.Unlock("hunter2", 60); err != nil {
		t.Fatal(err)
	}
	if err := w.HoldImportUnlock(); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.unlockUntil = 1
	w.mu.Unlock()
	if !w.IsUnlocked() {
		t.Fatal("import hold should keep the wallet open after the spend clock")
	}
	w.EndImportUnlock()
	if w.IsUnlocked() {
		t.Fatal("spend clock should lock the wallet when the import hold ends")
	}
}

func TestLockKeepsImportedScript(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	if _, err := w.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := w.Unlock("hunter2", 60); err != nil {
		t.Fatal(err)
	}
	sk := make([]byte, 32)
	sk[0] = 7
	wif, err := chain.EncodeWIF(sk, p.PrivKeyWIFVersion, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ImportPrivKey(wif, p.PrivKeyWIFVersion, p.PubkeyHashAddrID); err != nil {
		t.Fatal(err)
	}
	want := p2pkhScriptFromPubkey(p.PubkeyHashAddrID, mustPub(sk))
	if !scriptsContain(w.TrackedScripts(), want) {
		t.Fatal("imported script missing before lock")
	}
	if err := w.Lock(); err != nil {
		t.Fatal(err)
	}
	if w.IsUnlocked() {
		t.Fatal("wallet should be locked")
	}
	if !scriptsContain(w.TrackedScripts(), want) {
		t.Fatal("locked rescan cannot see the imported address")
	}
	addr := chain.ScriptPubKeyAddress(want, p.PubkeyHashAddrID, p.ScriptHashAddrID)
	if !addressBookHas(w.ListAddressEntries(p.PubkeyHashAddrID, p.ScriptHashAddrID), addr,
		func(e AddressEntry) bool { return e.IsImported }) {
		t.Fatalf("locked address book hides imported address %s", addr)
	}
}

func mustPub(sk []byte) *secp256k1.PublicKey {
	_, pub := secp256k1.PrivKeyFromBytes(sk)
	return pub
}

func scriptsContain(list [][]byte, want []byte) bool {
	for _, s := range list {
		if bytes.Equal(s, want) {
			return true
		}
	}
	return false
}

func TestChangePassphrase(t *testing.T) {
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	_, _ = w.Encrypt("old")
	_ = w.Unlock("old", 0)
	if err := w.ChangePassphrase("old", "new"); err != nil {
		t.Fatal(err)
	}
	_ = w.Lock()
	w2, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	if err := w2.Unlock("new", 0); err != nil {
		t.Fatal(err)
	}
	if err := w2.Unlock("old", 0); err == nil {
		t.Fatal("old passphrase should fail")
	}
}
