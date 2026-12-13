// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"path/filepath"
	"testing"

	"dogego/chain"
)

func TestListAddressEntriesIncludesFamilyAndSealedChange(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	changeAddr := w.PeekChangeAddress()
	if changeAddr == "" {
		t.Fatal("empty change address")
	}
	member, err := w.CreateFamilyMember("Kid 1")
	if err != nil {
		t.Fatal(err)
	}

	open := w.ListAddressEntries(p.PubkeyHashAddrID, p.ScriptHashAddrID)
	if !addressBookHas(open, changeAddr, func(e AddressEntry) bool { return e.IsChange && e.HDPath != "" }) {
		t.Fatalf("unlocked book missing change %s", changeAddr)
	}
	if !addressBookHas(open, member.Address, func(e AddressEntry) bool {
		return e.IsFamily && e.HDPath == member.Path && e.Label == "Kid 1"
	}) {
		t.Fatalf("unlocked book missing family %+v in %#v", member, open)
	}

	w.mu.Lock()
	w.hdSeed = nil
	w.priv = nil
	w.mu.Unlock()

	sealed := w.ListAddressEntries(p.PubkeyHashAddrID, p.ScriptHashAddrID)
	if !addressBookHas(sealed, changeAddr, func(e AddressEntry) bool { return e.IsChange && e.HDPath != "" }) {
		t.Fatalf("locked book missing change %s", changeAddr)
	}
	if !addressBookHas(sealed, member.Address, func(e AddressEntry) bool { return e.IsFamily && e.HDPath == member.Path }) {
		t.Fatalf("locked book missing family %s", member.Address)
	}

	// A locked save used to omit the public HD counters. Issued scripts stay in
	// order: the primary receive address, then change. Rebuild that two-script
	// case the way a wiped wallet.json looks.
	w.mu.Lock()
	var primary, changeScript []byte
	for _, pk := range w.hdPubScripts {
		addr := chain.ScriptPubKeyAddress(pk, p.PubkeyHashAddrID, p.ScriptHashAddrID)
		if addr == w.addr && primary == nil {
			primary = append([]byte(nil), pk...)
		}
		if addr == changeAddr && changeScript == nil {
			changeScript = append([]byte(nil), pk...)
		}
	}
	w.hdPubScripts = [][]byte{primary, changeScript}
	w.hdExternalNext = 0
	w.hdChangeNext = 0
	w.hdKeypool = nil
	w.hdChangeKeypool = nil
	w.mu.Unlock()
	wiped := w.ListAddressEntries(p.PubkeyHashAddrID, p.ScriptHashAddrID)
	if !addressBookHas(wiped, changeAddr, func(e AddressEntry) bool {
		return e.IsChange && e.HDPath == "m/44'/3'/0'/1/0"
	}) {
		t.Fatalf("locked book without counters missing change %s", changeAddr)
	}
}

func TestListAddressEntriesBalanceFromOwnedCoins(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	member, err := w.CreateFamilyMember("Kid 1")
	if err != nil {
		t.Fatal(err)
	}
	var hash [32]byte
	hash[0] = 7
	if w.ownedCoins == nil {
		w.ownedCoins = map[[36]byte]OwnedCoin{}
	}
	w.ownedCoins[walletOutpointKey(hash, 1)] = OwnedCoin{
		TxID: "0700000000000000000000000000000000000000000000000000000000000000",
		Vout: 1, Value: 150000000, Address: member.Address,
	}
	rows := w.ListAddressEntries(p.PubkeyHashAddrID, p.ScriptHashAddrID)
	if !addressBookHas(rows, member.Address, func(e AddressEntry) bool {
		return e.IsFamily && e.Balance > 1.499 && e.Balance < 1.501
	}) {
		t.Fatalf("family address balance missing: %+v", rows)
	}
}

func addressBookHas(rows []AddressEntry, addr string, ok func(AddressEntry) bool) bool {
	for _, e := range rows {
		if e.Address == addr && ok(e) {
			return true
		}
	}
	return false
}
