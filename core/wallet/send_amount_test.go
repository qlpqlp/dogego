// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"encoding/hex"
	"testing"

	"dogego/chain"
	"dogego/consensus"
	"dogego/wire"
)

func TestSendDisplayKoinuSelfTransfer(t *testing.T) {
	scriptA := []byte("wallet-a")
	scriptB := []byte("wallet-b")
	tracked := map[string][]byte{
		string(scriptA): scriptA,
		string(scriptB): scriptB,
	}
	vouts := []wire.TxOut{
		{Value: 5_500_000_000, PkScript: scriptB},
		{Value: 4_499_000_000, PkScript: scriptA},
	}
	got := SendDisplayKoinu(10_000_000_000, map[string]int64{
		"addr-b": 5_500_000_000,
		"addr-a": 4_499_000_000,
	}, "addr-a", vouts, tracked)
	if got != 5_500_000_000 {
		t.Fatalf("self-transfer got %d want 5500000000", got)
	}
}

func TestSendDisplayKoinuSkipsPQCarrier(t *testing.T) {
	var h [20]byte
	h[0] = 7
	payee := chain.P2PKHScriptFromPubKeyHash(h)
	carrier := consensus.BuildPQCarrierP2SHScriptPubKey()
	commit, err := consensus.BuildPQCommitmentScript(consensus.PQTagFalcon, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	vouts := []wire.TxOut{
		{Value: 7e8, PkScript: payee},
		{Value: 0, PkScript: commit},
		{Value: 1e8, PkScript: carrier},
		{Value: 1e8, PkScript: carrier},
	}
	got := SendDisplayKoinu(10e8, nil, "", vouts, map[string][]byte{})
	if got != 7e8 {
		t.Fatalf("displayed send %d want 700000000", got)
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	dest := PaymentDestAddress(vouts, map[string][]byte{}, p.PubkeyHashAddrID, p.ScriptHashAddrID)
	want := chain.ScriptPubKeyAddress(payee, p.PubkeyHashAddrID, p.ScriptHashAddrID)
	if dest != want {
		t.Fatalf("dest %q want %q", dest, want)
	}
}

func TestSendDisplayKoinuExternal(t *testing.T) {
	scriptA := []byte("wallet-a")
	tracked := map[string][]byte{string(scriptA): scriptA}
	vouts := []wire.TxOut{
		{Value: 5_500_000_000, PkScript: []byte("external")},
		{Value: 4_499_000_000, PkScript: scriptA},
	}
	got := SendDisplayKoinu(10_000_000_000, map[string]int64{"addr-a": 4_499_000_000}, "addr-a", vouts, tracked)
	if got != 5_500_000_000 {
		t.Fatalf("external send got %d want 5500000000", got)
	}
}

func TestSendDisplayKoinuChangeToDifferentOwnedAddress(t *testing.T) {
	scriptA := []byte("wallet-a")
	scriptB := []byte("wallet-b")
	external := []byte("external-payee")
	tracked := map[string][]byte{
		string(scriptA): scriptA,
		string(scriptB): scriptB,
	}
	vouts := []wire.TxOut{
		{Value: 4_499_000_000, PkScript: scriptB},
		{Value: 5_500_000_000, PkScript: external},
	}
	got := SendDisplayKoinu(10_000_000_000, map[string]int64{
		"addr-b": 4_499_000_000,
	}, "addr-a", vouts, tracked)
	if got != 5_500_000_000 {
		t.Fatalf("change to other owned addr got %d want 5500000000 (payment not change)", got)
	}
}

func TestSendDisplayKoinuConsolidationFeeOnly(t *testing.T) {
	scriptA := []byte("wallet-a")
	tracked := map[string][]byte{string(scriptA): scriptA}
	vouts := []wire.TxOut{{Value: 9_999_000_000, PkScript: scriptA}}
	got := SendDisplayKoinu(10_000_000_000, map[string]int64{"addr-a": 9_999_000_000}, "addr-a", vouts, tracked)
	if got != 1_000_000 {
		t.Fatalf("consolidation got %d want 1000000 fee", got)
	}
}

func testPayeeP2PKH(t *testing.T) (addr string, script []byte, pkhVer, shVer byte) {
	t.Helper()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	var h [20]byte
	for i := range h {
		h[i] = byte(0xB0 + i)
	}
	script = chain.P2PKHScriptFromPubKeyHash(h)
	addr = chain.Base58CheckEncode(p.PubkeyHashAddrID, h[:])
	if addr == "" {
		t.Fatal("empty payee address")
	}
	return addr, script, p.PubkeyHashAddrID, p.ScriptHashAddrID
}

func TestPaymentDestAddressSkipsChange(t *testing.T) {
	payee, payScript, pkh, sh := testPayeeP2PKH(t)
	change := []byte("wallet-change-script")
	tracked := map[string][]byte{string(change): change}
	vouts := []wire.TxOut{
		{Value: 4_000_000_000, PkScript: change},
		{Value: 5_000_000_000, PkScript: payScript},
	}
	got := PaymentDestAddress(vouts, tracked, pkh, sh)
	if got != payee {
		t.Fatalf("dest %q want %q", got, payee)
	}
}

func TestPaymentDestAddressRealSendWithChange(t *testing.T) {
	// Mainnet tx 7e2f6945eb504b4db3d218c14f11e6cc2de7cc22be58575c3143517e08b24eb8:
	// vout0 payment, vout1 OP_RETURN, vout2 change back to this wallet.
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	payHash, err := hex.DecodeString("f8e68192379ac91bd725f4e85b1aaa013acffd36")
	if err != nil {
		t.Fatal(err)
	}
	chgHash, err := hex.DecodeString("88e04eb73f44d8ed8e19e717c024a4c0504a96a4")
	if err != nil {
		t.Fatal(err)
	}
	var pay, chg [20]byte
	copy(pay[:], payHash)
	copy(chg[:], chgHash)
	payScript := chain.P2PKHScriptFromPubKeyHash(pay)
	chgScript := chain.P2PKHScriptFromPubKeyHash(chg)
	tracked := map[string][]byte{string(chgScript): chgScript}
	vouts := []wire.TxOut{
		{Value: 12_000_000, PkScript: payScript},
		{Value: 0, PkScript: []byte{0x6a, 0x24}},
		{Value: 77_736_000, PkScript: chgScript},
	}
	got := PaymentDestAddress(vouts, tracked, p.PubkeyHashAddrID, p.ScriptHashAddrID)
	want := chain.Base58CheckEncode(p.PubkeyHashAddrID, pay[:])
	if got != want {
		t.Fatalf("dest %q want payee %q (not change %q)", got, want, chain.Base58CheckEncode(p.PubkeyHashAddrID, chg[:]))
	}
}

func TestDropChangeReceives(t *testing.T) {
	rows := []ScannedTx{
		{TxID: "aa", Category: "receive", Address: "DIn", AmountKoinu: 1e8},
		{TxID: "bb", Category: "send", Address: "DPayee", AmountKoinu: -5e7},
		{TxID: "bb", Category: "receive", Address: "DChange", AmountKoinu: 4e7},
	}
	got := DropChangeReceives(rows)
	if len(got) != 2 {
		t.Fatalf("rows=%d want 2 (incoming + send, no change)", len(got))
	}
	for _, r := range got {
		if r.Category == "receive" && r.TxID == "bb" {
			t.Fatal("change receive must be dropped")
		}
	}
}
