// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dogevm

import "testing"

func TestMakeParsePaymentURI_DogecoinVM(t *testing.T) {
	// Valid mainnet P2PKH prefix D - use a known-shaped address from DogeGo tests if needed.
	// DecodeAddress validates checksum; use DogeFund genesis-style only if valid.
	addr := "DBus3bamQjgJULBJtYXpEzDWQRwF5iwxgC"
	uri, err := MakePaymentURI(SchemeDogecoinVM, addr, "1.5", "Shop", "Order 1")
	if err != nil {
		t.Fatal(err)
	}
	if !startsWith(uri, "dogecoinvm:"+addr+"?") {
		t.Fatalf("uri=%s", uri)
	}
	got, err := ParsePaymentURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	if got.Scheme != SchemeDogecoinVM || got.Address != addr || got.Amount != "1.5" || got.Label != "Shop" {
		t.Fatalf("%+v", got)
	}
}

func TestParsePaymentURI_RefuseBare(t *testing.T) {
	if _, err := ParsePaymentURI("DBus3bamQjgJULBJtYXpEzDWQRwF5iwxgC"); err == nil {
		t.Fatal("expected error for bare address")
	}
}

func TestParsePaymentURI_RefuseReqParam(t *testing.T) {
	addr := "DBus3bamQjgJULBJtYXpEzDWQRwF5iwxgC"
	_, err := ParsePaymentURI("dogecoinvm:" + addr + "?req-foo=1")
	if err == nil {
		t.Fatal("expected req- refusal")
	}
}

func startsWith(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
