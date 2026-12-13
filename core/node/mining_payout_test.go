// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"strings"
	"testing"

	"dogego/chain"
)

func testP2PKH(t *testing.T, p chain.Params, fill byte) string {
	t.Helper()
	var h [20]byte
	for i := range h {
		h[i] = fill
	}
	s := chain.Base58CheckEncode(p.PubkeyHashAddrID, h[:])
	if s == "" {
		t.Fatal("encode failed")
	}
	return s
}

func TestResolveMiningPayoutPrefersValidConfig(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	configured := testP2PKH(t, p, 1)
	wallet := testP2PKH(t, p, 2)
	pay, warn := resolveMiningPayout(p, "  "+configured+"  ", wallet)
	if warn != "" || pay.Addr != configured || pay.Source != "miningaddress" {
		t.Fatalf("pay=%+v warn=%q", pay, warn)
	}
	if !strings.Contains(pay.logLine(""), "configured miningaddress "+configured) {
		t.Fatalf("log=%q", pay.logLine(""))
	}
}

func TestResolveMiningPayoutRejectsOtherNetwork(t *testing.T) {
	main, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	testnet, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	mainAddr := testP2PKH(t, main, 3)
	wallet := testP2PKH(t, testnet, 4)
	pay, warn := resolveMiningPayout(testnet, mainAddr, wallet)
	if warn == "" || pay.Addr != wallet || pay.Source != "wallet" {
		t.Fatalf("pay=%+v warn=%q", pay, warn)
	}
	if !strings.Contains(pay.logLine(warn), wallet) {
		t.Fatalf("log=%q", pay.logLine(warn))
	}
}

func TestResolveMiningPayoutEmptyUsesWallet(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	wallet := testP2PKH(t, p, 5)
	pay, warn := resolveMiningPayout(p, "", wallet)
	if warn != "" || pay.Addr != wallet || pay.Source != "wallet" {
		t.Fatalf("pay=%+v warn=%q", pay, warn)
	}
	pay, warn = resolveMiningPayout(p, "not-an-address", "")
	if warn == "" || pay.Addr != "" {
		t.Fatalf("invalid empty fallback pay=%+v warn=%q", pay, warn)
	}
}
