// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"strings"
	"testing"
)

func TestFamilyRemoveKeepsAddressAndKey(t *testing.T) {
	const ver = byte(0x71)
	w, err := LoadOrCreate(t.TempDir()+"/wallet.json", ver)
	if err != nil {
		t.Fatal(err)
	}
	defer w.CloseTxDB()
	m, err := w.CreateFamilyMember("Kid")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.RemoveFamilyMember(m.ID); err != nil {
		t.Fatal(err)
	}
	if len(w.ListFamilyMembers()) != 0 {
		t.Fatal("family list still has the member")
	}
	var kept *AddressEntry
	for _, e := range w.ListAddressEntries(ver, 0) {
		if e.Address == m.Address {
			cp := e
			kept = &cp
			break
		}
	}
	if kept == nil {
		t.Fatal("address book dropped the family address")
	}
	if kept.IsFamily {
		t.Fatal("removed member is still a family row")
	}
	if kept.HDPath == "" {
		t.Fatal("path was dropped")
	}
	if _, err := w.PrivKeyForAddress(m.Address); err != nil {
		t.Fatal(err)
	}
}

func TestForgetAddressGuardsHDWallet(t *testing.T) {
	const ver = byte(0x71)
	w, err := LoadOrCreate(t.TempDir()+"/wallet.json", ver)
	if err != nil {
		t.Fatal(err)
	}
	defer w.CloseTxDB()
	primary := w.Address()
	if _, err := w.ForgetAddress(primary, "not-the-address"); err == nil {
		t.Fatal("expected typed-address refusal")
	}
	if w.Address() != primary {
		t.Fatal("mismatched confirm changed the wallet")
	}
	child, err := w.NewReceiveAddress()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.ForgetAddress(primary, primary); err == nil {
		t.Fatal("HD wallet with another address was removed")
	}
	if _, err := w.ForgetAddress(child, child); err != nil {
		t.Fatal(err)
	}
	if w.Address() != primary {
		t.Fatal("removing one address removed the HD wallet")
	}
	if _, err := w.PrivKeyForAddress(child); err == nil {
		t.Fatal("removed address is still spendable")
	}
	out, err := w.ForgetAddress(primary, primary)
	if err != nil {
		t.Fatal(err)
	}
	if !out.CreatedEmpty || w.Address() == primary || w.Address() == "" {
		t.Fatalf("outcome %+v addr %s", out, w.Address())
	}
}

func TestForgetImportedAddressKeepsTheRest(t *testing.T) {
	const ver = byte(0x71)
	w, err := LoadOrCreate(t.TempDir()+"/wallet.json", ver)
	if err != nil {
		t.Fatal(err)
	}
	defer w.CloseTxDB()
	primary := w.Address()
	m := strings.Repeat("abandon ", 11) + "about"
	imported, err := w.RestoreFromMnemonic(m, "")
	if err != nil {
		t.Fatal(err)
	}
	var child string
	for _, e := range w.ListAddressEntries(ver, 0) {
		if e.IsImported && !e.IsHDRoot && !e.IsChange {
			child = e.Address
			break
		}
	}
	if child == "" {
		t.Fatal("imported wallet has no other address")
	}
	if _, err := w.ForgetAddress(imported, imported); err == nil {
		t.Fatal("imported HD wallet with other addresses was removed")
	}
	if _, err := w.ForgetAddress(child, child); err != nil {
		t.Fatal(err)
	}
	if w.Address() != primary {
		t.Fatal("primary HD wallet changed")
	}
	if _, err := w.PrivKeyForAddress(imported); err != nil {
		t.Fatal(err)
	}
	if _, err := w.PrivKeyForAddress(child); err == nil {
		t.Fatal("removed imported address is still spendable")
	}
	if _, err := w.PrivKeyForAddress(primary); err != nil {
		t.Fatal(err)
	}
}
