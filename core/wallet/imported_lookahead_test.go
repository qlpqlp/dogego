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
)

// Test-only fixture seeds: fixed bytes, never real wallet material.
func testOnlySeed(fill byte, n int) []byte { return bytes.Repeat([]byte{fill}, n) }

func newLookaheadTestWallet(t *testing.T) (*Disk, chain.Params, string) {
	t.Helper()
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
	return w, p, path
}

func TestImportedSeedKeepsCoreSizedLookahead(t *testing.T) {
	w, _, _ := newLookaheadTestWallet(t)
	w.mu.Lock()
	if _, err := w.addMnemonicLocked(testOnlySeed(0x11, 64)); err != nil {
		w.mu.Unlock()
		t.Fatal(err)
	}
	acc := w.importedHD[0]
	w.mu.Unlock()
	if len(acc.Receive) != importedHDGap || len(acc.Change) != importedHDGap || importedHDGap != 100 {
		t.Fatalf("lookahead receive=%d change=%d, want 100 each", len(acc.Receive), len(acc.Change))
	}
}

func TestImportedSeedTopsUpPastUsedIndex(t *testing.T) {
	w, _, _ := newLookaheadTestWallet(t)
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.addMnemonicLocked(testOnlySeed(0x12, 64)); err != nil {
		t.Fatal(err)
	}
	used := w.importedHD[0].Receive[95]
	added := w.topUpImportedHDLocked(func(a string) bool { return a == used })
	acc := w.importedHD[0]
	if len(acc.Receive) != 96+importedHDGap {
		t.Fatalf("receive=%d after use at 95, want %d", len(acc.Receive), 96+importedHDGap)
	}
	if len(acc.Change) != importedHDGap {
		t.Fatalf("change=%d, unused branch should stay at %d", len(acc.Change), importedHDGap)
	}
	if len(added) != 96 {
		t.Fatalf("added %d scripts, want 96", len(added))
	}
	want, err := deriveHDAt(acc.Seed, w.addrVer, bip44ReceivePath(0, 150))
	if err != nil || acc.Receive[150] != want.Addr {
		t.Fatalf("receive[150]=%s, want %s (%v)", acc.Receive[150], want.Addr, err)
	}
}

func TestCoreHDSeedUsesCorePaths(t *testing.T) {
	w, _, _ := newLookaheadTestWallet(t)
	seed := testOnlySeed(0x21, 32)
	root, _, err := w.AddCoreHDSeed(seed, false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	d0, err := deriveHDAt(seed, w.addrVer, []uint32{hardenedFlag, hardenedFlag, hardenedFlag})
	if err != nil || root != d0.Addr {
		t.Fatalf("root=%s, want m/0'/0'/0' %s (%v)", root, d0.Addr, err)
	}
	w.mu.Lock()
	acc := w.importedHD[0]
	w.mu.Unlock()
	if len(acc.Receive) != importedHDGap || len(acc.Change) != 0 {
		t.Fatalf("pre-split Core seed receive=%d change=%d, want %d and 0", len(acc.Receive), len(acc.Change), importedHDGap)
	}
	if path, change, ok := w.AddressHDPath(acc.Receive[3]); !ok || change || path != "m/0'/0'/3'" {
		t.Fatalf("path=%q change=%v ok=%v, want m/0'/0'/3'", path, change, ok)
	}
	if w.OwnedIndexSeeded() {
		t.Fatal("a new Core seed must walk chainstate for coins it already holds")
	}

	split := testOnlySeed(0x22, 32)
	if _, _, err := w.AddCoreHDSeed(split, true, 0, 0); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	acc = w.importedHD[1]
	w.mu.Unlock()
	c0, _ := deriveHDAt(split, w.addrVer, []uint32{hardenedFlag, hardenedFlag + 1, hardenedFlag})
	if len(acc.Change) != importedHDGap || acc.Change[0] != c0.Addr {
		t.Fatalf("split Core seed change[0]=%v, want m/0'/1'/0' %s", acc.Change, c0.Addr)
	}
}

func TestCoreHDSeedMustDeriveItsOwnKeys(t *testing.T) {
	w, p, _ := newLookaheadTestWallet(t)
	seed := testOnlySeed(0x23, 32)
	if _, _, err := w.AddCoreHDSeed(seed, false, 5, 0); err == nil {
		t.Fatal("seed with issued keys but no matching imported key must be refused")
	}
	d2, err := deriveHDAt(seed, w.addrVer, []uint32{hardenedFlag, hardenedFlag, hardenedFlag + 2})
	if err != nil {
		t.Fatal(err)
	}
	wif, err := chain.EncodeWIF(d2.Priv.Serialize(), p.PrivKeyWIFVersion, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ImportPrivKey(wif, p.PrivKeyWIFVersion, p.PubkeyHashAddrID); err != nil {
		t.Fatal(err)
	}
	_, matched, err := w.AddCoreHDSeed(seed, false, 5, 0)
	if err != nil || matched != 1 {
		t.Fatalf("matched=%d err=%v, want 1 match", matched, err)
	}
	w.mu.Lock()
	n := len(w.importedHD[0].Receive)
	w.mu.Unlock()
	if n != 5+importedHDGap {
		t.Fatalf("receive=%d, want hdchain counter 5 + %d", n, importedHDGap)
	}
}

func TestOlderImportedSeedGrowsOnLoad(t *testing.T) {
	w, p, path := newLookaheadTestWallet(t)
	w.mu.Lock()
	if _, err := w.addMnemonicLocked(testOnlySeed(0x13, 64)); err != nil {
		w.mu.Unlock()
		t.Fatal(err)
	}
	w.importedHD[0].Receive = w.importedHD[0].Receive[:20]
	w.importedHD[0].Change = w.importedHD[0].Change[:20]
	w.ownedSeeded = true
	if err := w.saveLocked(); err != nil {
		w.mu.Unlock()
		t.Fatal(err)
	}
	w.mu.Unlock()
	w.Close()

	w2, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	w2.mu.Lock()
	acc := w2.importedHD[0]
	w2.mu.Unlock()
	if len(acc.Receive) != importedHDGap || len(acc.Change) != importedHDGap {
		t.Fatalf("after load receive=%d change=%d, want %d", len(acc.Receive), len(acc.Change), importedHDGap)
	}
	if w2.OwnedIndexSeeded() {
		t.Fatal("addresses added on load may already hold coins; chainstate must be walked again")
	}
}
