// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"strings"
	"testing"
)

func TestPQCarrierSendFallback(t *testing.T) {
	if !pqCarrierSendFallback(-6, "sendtoaddress: not enough coins to pay the full amount and hold the post-quantum proof (2.01 DOGE is reserved from your balance and returns except a 0.01 DOGE reveal fee)") {
		t.Fatal("proof hold should fall back to a plain payment")
	}
	if !pqCarrierSendFallback(-8, "pq carrier: insufficient change") {
		t.Fatal("insufficient change should fall back")
	}
	if pqCarrierSendFallback(-6, "Insufficient funds") {
		t.Fatal("a plain insufficient-funds error must not be treated as a proof hold")
	}
	if pqCarrierSendFallback(-8, "sendtoaddress: unknown pq_tag") {
		t.Fatal("unknown tag must not fall back")
	}
	if pqCarrierSendFallback(-8, "sendtoaddress: post-quantum proof needs a change address that is not the recipient") {
		t.Fatal("change-address clash must not fall back")
	}
	if pqCarrierSendFallback(-8, "sendtoaddress: decode funded tx") {
		t.Fatal("build errors must not fall back")
	}
	if pqCarrierSendFallback(-13, "wallet locked") {
		t.Fatal("lock errors must not fall back")
	}
	if got := pqCarrierHoldDOGE("FLC1"); got != 2 {
		t.Fatalf("falcon hold %v", got)
	}
	if got := pqCarrierHoldDOGE("DIL2"); got != 3 {
		t.Fatalf("dilithium hold %v", got)
	}
	if !strings.Contains(pqCarrierSkippedNote("DIL2"), "about 3 DOGE") {
		t.Fatal(pqCarrierSkippedNote("DIL2"))
	}
	if got := pqCarrierHoldDOGE("RCG4"); got != 24 {
		t.Fatalf("raccoon hold %v", got)
	}
}

func TestWalletBroadcastPQCarrierPaymentNilFundOptsNoPanic(t *testing.T) {
	paths := &DataPaths{
		WalletPqCarrierEnabled: func() bool { return true },
		WalletPQCarrierKeyMaterial: func(string) (string, []byte, []byte, error) {
			return "", nil, nil, errPQCarrierTestAbort
		},
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic with nil extraFundOpts: %v", r)
		}
	}()
	_, code, _ := walletBroadcastPQCarrierPayment(
		"testnet", paths, nil, nil, nil, nil,
		map[string]float64{"D9TestAddress": 1.0},
		func([]byte) error { return nil },
		false, 0, "sendtoaddress", nil,
	)
	if code == 0 {
		t.Fatal("expected error before broadcast")
	}
}

var errPQCarrierTestAbort = errString("pq carrier test abort")

type errString string

func (e errString) Error() string { return string(e) }
