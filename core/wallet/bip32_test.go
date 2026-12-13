// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"encoding/hex"
	"testing"
)

// BIP32 test vector 1 chain m/0'/1 (hardened, then a normal child).
// https://github.com/bitcoin/bips/blob/master/bip-0032.mediawiki#test-vector-1
func TestBIP32Vector1NonHardenedChild(t *testing.T) {
	seed, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	got, err := exportXprv(seed, []uint32{hardenedFlag, 1}, 0x0488ADE4)
	if err != nil {
		t.Fatal(err)
	}
	const want = "xprv9wTYmMFdV23N2TdNG573QoEsfRrWKQgWeibmLntzniatZvR9BmLnvSxqu53Kw1UmYPxLgboyZQaXwTCg8MSY3H2EU4pWcQDnRnrVA1xe8fs"
	if got != want {
		t.Fatalf("m/0'/1\n got %s\nwant %s", got, want)
	}
}

func TestHDNewReceiveAddressesDistinct(t *testing.T) {
	p := byte(0x41)
	w := &Disk{path: t.TempDir() + "/w.json", addrVer: p}
	if err := w.initHDLocked(); err != nil {
		t.Fatal(err)
	}
	a0 := w.DefaultAddress()
	a1, err := w.NewReceiveAddress()
	if err != nil {
		t.Fatal(err)
	}
	if a0 == a1 {
		t.Fatalf("expected new address, got %s", a1)
	}
	a2, err := w.NewReceiveAddress()
	if err != nil {
		t.Fatal(err)
	}
	if a1 == a2 {
		t.Fatalf("expected distinct addresses")
	}
	scripts := w.SpendScripts()
	if len(scripts) < 3 {
		t.Fatalf("spend scripts %d", len(scripts))
	}
}

func TestHDDeriveStable(t *testing.T) {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	d1, err := deriveHDAt(seed, 0x41, bip44ReceivePath(0, 5))
	if err != nil {
		t.Fatal(err)
	}
	d2, err := deriveHDAt(seed, 0x41, bip44ReceivePath(0, 5))
	if err != nil {
		t.Fatal(err)
	}
	if d1.Addr != d2.Addr {
		t.Fatalf("%s vs %s", d1.Addr, d2.Addr)
	}
	if !d1.Priv.Key.Equals(&d2.Priv.Key) {
		t.Fatal("priv mismatch")
	}
}

func TestReloadKeepsLegacyBIP32Address(t *testing.T) {
	dir := t.TempDir()
	w, err := LoadOrCreate(dir+"/wallet.json", 0x1e)
	if err != nil {
		t.Fatal(err)
	}
	d, err := deriveHDAtMode(w.hdSeed, w.addrVer, bip44ReceivePath(0, 0), true)
	if err != nil {
		t.Fatal(err)
	}
	if d.Addr == w.Address() {
		t.Fatal("legacy and standard receive addresses match")
	}
	w.mu.Lock()
	w.priv = d.Priv
	w.addr = d.Addr
	w.hdLegacyBIP32 = false
	w.hdBIP32Decided = false
	err = w.saveLocked()
	w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	w.CloseTxDB()
	w2, err := LoadOrCreate(dir+"/wallet.json", 0x1e)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.CloseTxDB()
	if w2.Address() != d.Addr {
		t.Fatalf("reload %s want legacy %s", w2.Address(), d.Addr)
	}
	if !w2.hdLegacyBIP32 {
		t.Fatal("legacy mode was not kept")
	}
}
