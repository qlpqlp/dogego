// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"testing"

	"dogego/wire"
)

func p2pkhScript(tag byte) []byte {
	pk := []byte{0x76, 0xa9, 0x14}
	for i := 0; i < 20; i++ {
		pk = append(pk, tag)
	}
	return append(pk, 0x88, 0xac)
}

func TestBlockMayContainWallet(t *testing.T) {
	trackedScript := p2pkhScript(0x11)
	other := p2pkhScript(0x22)
	hdr := make([]byte, 80)
	hdr[0] = 1

	missTx := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{1}, PrevIdx: 1, Script: append([]byte(nil), trackedScript...), Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: []byte{0x51}}},
	}
	miss := testOnlyBlockRaw(t, hdr, []*wire.Tx{missTx})
	if blockMayContainWallet(miss, [][]byte{trackedScript}, nil) {
		t.Fatal("script bytes inside a scriptSig are not a wallet output")
	}

	pay := testOnlyBlockRaw(t, hdr, []*wire.Tx{{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{1}, PrevIdx: 1, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: trackedScript}},
	}})
	if !blockMayContainWallet(pay, [][]byte{trackedScript}, nil) {
		t.Fatal("expected output script to match")
	}
	if blockMayContainWallet(pay, [][]byte{other}, nil) {
		t.Fatal("unrelated p2pkh matched")
	}

	var prevHash [32]byte
	prevHash[0] = 0xab
	prevHash[31] = 0xcd
	owned := map[[36]byte]walletCoin{
		walletOutpointKey(prevHash, 3): {value: 1000, script: trackedScript, addr: "DTest"},
	}
	spend := testOnlyBlockRaw(t, hdr, []*wire.Tx{{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: prevHash, PrevIdx: 3, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: []byte{0x51}}},
	}})
	if !blockMayContainWallet(spend, nil, owned) {
		t.Fatal("expected owned prevout to match")
	}
	otherVout := map[[36]byte]walletCoin{
		walletOutpointKey(prevHash, 4): {value: 1000},
	}
	if blockMayContainWallet(spend, nil, otherVout) {
		t.Fatal("different vout matched")
	}
	if !blockMayContainWallet([]byte{1, 2, 3}, [][]byte{trackedScript}, nil) {
		t.Fatal("unreadable block must fall through to a full decode")
	}
	if blockMayContainWallet(pay, nil, nil) {
		t.Fatal("empty wallet must not match")
	}
}

func TestBlockMayContainSameBlockSpend(t *testing.T) {
	script := p2pkhScript(0x33)
	st := newScanState([][]byte{script}, 0x1e, 0x16, nil)
	var prev [32]byte
	prev[0] = 0x44
	st.owned[walletOutpointKey(prev, 1)] = walletCoin{value: 50, script: script, addr: "D", height: 1}
	// Spend one coin and receive one. The count stays the same. The next block
	// spends the new coin, so the probe has to see the updated outpoint.
	hdr := make([]byte, 80)
	hdr[0] = 1
	first := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: prev, PrevIdx: 1, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 40, PkScript: script}},
	}
	raw1 := testOnlyBlockRaw(t, hdr, []*wire.Tx{first})
	if _, err := scanBlocksWithState(nil, nil, st, 2, 2, nil, func(int64, [32]byte) ([]byte, error) {
		return raw1, nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	changeKey := walletOutpointKey(first.TxHash(), 0)
	if _, ok := st.owned[changeKey]; !ok {
		t.Fatal("change output was not recorded")
	}
	second := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: first.TxHash(), PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 30, PkScript: []byte{0x51}}},
	}
	raw2 := testOnlyBlockRaw(t, hdr, []*wire.Tx{second})
	rows, err := scanBlocksWithState(nil, nil, st, 3, 3, nil, func(int64, [32]byte) ([]byte, error) {
		return raw2, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.owned[changeKey]; ok {
		t.Fatal("change coin still owned after the next block spent it")
	}
	var sawSend bool
	for _, r := range rows {
		if r.Category == "send" {
			sawSend = true
		}
	}
	if !sawSend {
		t.Fatal("spend of the change coin was not recorded")
	}
}
