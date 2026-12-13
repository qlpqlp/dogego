// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/secp256k1"
)

func TestImportPrivKeyAddsCosignerWithoutChangingSpendAddress(t *testing.T) {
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
	spendAddr := w.Address()

	sk := make([]byte, 32)
	sk[0] = 42
	cosignerWIF, err := chain.EncodeWIF(sk, p.PrivKeyWIFVersion, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ImportPrivKey(cosignerWIF, p.PrivKeyWIFVersion, p.PubkeyHashAddrID); err != nil {
		t.Fatal(err)
	}
	if w.Address() != spendAddr {
		t.Fatalf("spend address changed: %s -> %s", spendAddr, w.Address())
	}
	wifs, err := w.AllWIFs(p.PrivKeyWIFVersion)
	if err != nil {
		t.Fatal(err)
	}
	if len(wifs) != 2 {
		t.Fatalf("wifs %d", len(wifs))
	}

	w2, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	if len(w2.extraPrivHex) != 1 {
		t.Fatalf("extra keys %d", len(w2.extraPrivHex))
	}
}

func TestImportedKeyStaysKnownWhenLocked(t *testing.T) {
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

	sk := make([]byte, 32)
	sk[0] = 7
	wif, err := chain.EncodeWIF(sk, p.PrivKeyWIFVersion, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ImportPrivKey(wif, p.PrivKeyWIFVersion, p.PubkeyHashAddrID); err != nil {
		t.Fatal(err)
	}
	importedPriv, _ := secp256k1.PrivKeyFromBytes(sk)
	if importedPriv == nil {
		t.Fatal("bad key")
	}
	addr := p2pkh(p.PubkeyHashAddrID, importedPriv.PubKey())
	if !w.ContainsAddress(addr) {
		t.Fatal("imported key address missing before lock")
	}
	got, err := w.PrivKeyForAddress(addr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Serialize(), sk) {
		t.Fatal("imported key mismatch")
	}
	if !scriptListHasAddress(w.SpendScripts(), p.PubkeyHashAddrID, addr) {
		t.Fatal("imported key script missing from spend scripts")
	}

	if _, err := w.Encrypt("test-pass"); err != nil {
		t.Fatal(err)
	}
	if !w.ContainsAddress(addr) {
		t.Fatal("imported key address missing while locked")
	}
	if _, err := w.PrivKeyForAddress(addr); !errors.Is(err, ErrWalletLocked) {
		t.Fatalf("locked lookup err %v", err)
	}
	if err := w.Unlock("test-pass", 0); err != nil {
		t.Fatal(err)
	}
	got, err = w.PrivKeyForAddress(addr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Serialize(), sk) {
		t.Fatal("imported key mismatch after unlock")
	}
}

func scriptListHasAddress(scripts [][]byte, ver byte, addr string) bool {
	for _, pk := range scripts {
		if chain.ScriptPubKeyAddress(pk, ver, 0) == addr {
			return true
		}
	}
	return false
}

func TestKeyImportBatchWritesOnce(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	w.BeginKeyImport()
	for i := byte(1); i <= 3; i++ {
		sk := make([]byte, 32)
		sk[0] = i
		wif, err := chain.EncodeWIF(sk, p.PrivKeyWIFVersion, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.ImportPrivKey(wif, p.PrivKeyWIFVersion, p.PubkeyHashAddrID); err != nil {
			t.Fatal(err)
		}
	}
	mid, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	if len(mid.extraPrivHex) != 0 {
		t.Fatalf("batch must not write keys before EndKeyImport, got %d", len(mid.extraPrivHex))
	}
	mid.Close()
	if err := w.EndKeyImport(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	done, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	done.Close()
	if len(done.extraPrivHex) != 3 {
		t.Fatalf("extra keys %d", len(done.extraPrivHex))
	}
}
