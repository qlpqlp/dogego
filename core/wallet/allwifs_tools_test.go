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

func TestAllWIFsIncludesUnlockedFamilyAndCheck(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	member, err := w.CreateFamilyMember("Kid")
	if err != nil {
		t.Fatal(err)
	}
	locked, err := w.AllWIFs(p.PrivKeyWIFVersion)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.SetFamilySpendUnlocked(member.ID, true); err != nil {
		t.Fatal(err)
	}
	priv, err := w.PrivKeyForAddress(member.Address)
	if err != nil {
		t.Fatal(err)
	}
	famWIF, err := chain.EncodeWIF(priv.Serialize(), p.PrivKeyWIFVersion, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, wif := range locked {
		if wif == famWIF {
			t.Fatal("locked family key was included in AllWIFs")
		}
	}
	chk, err := w.CreateBankCheck(p.ScriptHashAddrID, p.PrivKeyWIFVersion, CheckDraft{
		PayTo: "Alex", Amount: 1, UnlockUnix: 1_800_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	wifs, err := w.AllWIFs(p.PrivKeyWIFVersion)
	if err != nil {
		t.Fatal(err)
	}
	haveFam, haveCheck := false, false
	for _, wif := range wifs {
		if wif == famWIF {
			haveFam = true
		}
		if wif == chk.CashoutWIF {
			haveCheck = true
		}
	}
	if !haveFam || !haveCheck {
		t.Fatalf("family=%v check=%v", haveFam, haveCheck)
	}
}
