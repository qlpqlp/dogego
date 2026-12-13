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

func TestSendContactsRoundTrip(t *testing.T) {
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	addr := w.Address()
	if err := w.SetSendContact(addr, "Tip jar"); err != nil {
		t.Fatal(err)
	}
	w2, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	rows := w2.ListSendContacts()
	if len(rows) != 1 || rows[0].Address != addr || rows[0].Label != "Tip jar" {
		t.Fatalf("contacts %#v", rows)
	}
	if err := w2.SetSendContact(addr, ""); err != nil {
		t.Fatal(err)
	}
	if len(w2.ListSendContacts()) != 0 {
		t.Fatal("expected contact removed")
	}
}
