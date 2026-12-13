// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"dogego/chain"
)

func TestBankCheckAndFamilyRoundTrip(t *testing.T) {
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
	unlock := int64(1_800_000_000)
	expire := unlock + 86400
	chk, err := w.CreateBankCheck(p.ScriptHashAddrID, p.PrivKeyWIFVersion, CheckDraft{
		PayTo: "Alex", Amount: 2, UnlockUnix: unlock, ExpireUnix: expire, Memo: "lunch",
	})
	if err != nil {
		t.Fatal(err)
	}
	ver, h160, err := chain.Base58CheckDecode(chk.Address)
	if err != nil || ver != p.ScriptHashAddrID || h160 == [20]byte{} {
		t.Fatalf("check address %s ver %d err %v", chk.Address, ver, err)
	}
	redeem, err := hex.DecodeString(chk.RedeemHex)
	if err != nil || len(redeem) == 0 || redeem[0] != 0x63 {
		t.Fatalf("redeem %x err %v", redeem, err)
	}
	if !strings.Contains(string(redeem), string(h160[:])) && chk.CashoutWIF == "" {
		t.Fatal("expected cash-out key")
	}
	if _, _, err := chain.DecodeWIF(chk.CashoutWIF, p.PrivKeyWIFVersion); err != nil {
		t.Fatal(err)
	}
	if chk.HDPath != "m/44'/3'/0'/4/0" {
		t.Fatalf("check path %s", chk.HDPath)
	}
	if len(w.WatchScripts()) == 0 || len(w.WatchRedeemScript(chain.P2SHScriptFromScriptHash(h160))) == 0 {
		t.Fatal("check was not watch-imported")
	}
	w2, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	rows := w2.ListBankChecks(p.PrivKeyWIFVersion)
	if len(rows) != 1 || rows[0].Address != chk.Address || rows[0].CashoutWIF != chk.CashoutWIF || rows[0].PayTo != "Alex" {
		t.Fatalf("reloaded %#v", rows)
	}
	w2.checkKeyHex = nil
	restored := w2.ListBankChecks(p.PrivKeyWIFVersion)
	if len(restored) != 1 || restored[0].CashoutWIF != chk.CashoutWIF {
		t.Fatalf("check key was not restored from HD path %#v", restored)
	}

	a, err := w2.CreateFamilyMember("Sam")
	if err != nil {
		t.Fatal(err)
	}
	b, err := w2.CreateFamilyMember("Riley")
	if err != nil {
		t.Fatal(err)
	}
	if a.Index != 0 || b.Index != 1 || a.Address == b.Address || a.Address == "" {
		t.Fatalf("members %#v %#v", a, b)
	}
	if a.Path != "m/44'/3'/0'/3/0" || a.Path == chk.HDPath {
		t.Fatalf("family path %s check %s", a.Path, chk.HDPath)
	}
	if _, _, err := chain.Base58CheckDecode(a.Address); err != nil {
		t.Fatal(err)
	}
	act, err := w2.FamilyActivationKey(a.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(act.Xprv, "tprv") {
		t.Fatalf("testnet xprv %s", act.Xprv)
	}
	if len(w2.FamilySpendLockedAddresses()) != 2 {
		t.Fatalf("locked addresses %v", w2.FamilySpendLockedAddresses())
	}
	var saw bool
	for _, s := range w2.SpendScripts() {
		if chain.ScriptPubKeyAddress(s, p.PubkeyHashAddrID, p.ScriptHashAddrID) == a.Address {
			saw = true
		}
	}
	if saw {
		t.Fatal("locked family address is spendable")
	}
	var tracked bool
	for _, s := range w2.TrackedScripts() {
		if chain.ScriptPubKeyAddress(s, p.PubkeyHashAddrID, p.ScriptHashAddrID) == a.Address {
			tracked = true
		}
	}
	if !tracked {
		t.Fatal("family address is not tracked")
	}
	if _, err := w2.PrivKeyForAddress(a.Address); err == nil {
		t.Fatal("locked family key was returned")
	}
	if _, err := w2.SetFamilySpendUnlocked(a.ID, true); err != nil {
		t.Fatal(err)
	}
	priv, err := w2.PrivKeyForAddress(a.Address)
	if err != nil || priv == nil {
		t.Fatal(err)
	}
	if _, err := w2.SetFamilySpendUnlocked(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.PrivKeyForAddress(a.Address); err == nil {
		t.Fatal("relocked family key was returned")
	}
	again, err := w2.FamilyActivationKey(a.ID, false)
	if err != nil || again.Xprv != act.Xprv {
		t.Fatalf("xprv changed %v", err)
	}
	main, err := exportFamilyXprv(w2.hdSeed, a.Index, true)
	if err != nil || !strings.HasPrefix(main, "dgpv") {
		t.Fatalf("mainnet xprv %s %v", main, err)
	}
	cosAddr, cosPub, cosPath, err := w2.NewCosignerPubKey()
	if err != nil {
		t.Fatal(err)
	}
	if cosPath != "m/44'/3'/0'/5/0" || cosAddr == "" || cosAddr == a.Address || cosAddr == w2.DefaultAddress() || len(cosPub) != 66 {
		t.Fatalf("cosigner %s %s %s", cosPath, cosAddr, cosPub)
	}
}
