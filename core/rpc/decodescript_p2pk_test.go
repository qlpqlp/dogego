// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/hex"
	"testing"

	"dogego/chain"
)

// Mainnet block 6431696 pays its coinbase to a bare pubkey. Core 1.14 lists the
// pubkey's address, and pool trackers read it as the payout address.
func TestScriptPubKeyDecodeP2PKListsAddress(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	script, _ := hex.DecodeString("2103a7d77e9a447db8c5950f0755e332d0c58556d3c6f123b7bd67f0a204e2ab29ffac")
	out := scriptPubKeyDecode(script, p)
	addrs, _ := out["addresses"].([]interface{})
	if out["type"] != "pubkey" || len(addrs) != 1 || addrs[0] != "DFe9KZVVoHfj2arKkpTyhkf5mVTNd539Tw" {
		t.Fatalf("type=%v addresses=%v", out["type"], out["addresses"])
	}
	bad := append([]byte{0x21, 0x05}, make([]byte, 32)...)
	bad = append(bad, 0xac)
	if a, _ := scriptPubKeyDecode(bad, p)["addresses"].([]interface{}); len(a) != 0 {
		t.Fatalf("invalid pubkey header got addresses %v", a)
	}
}
