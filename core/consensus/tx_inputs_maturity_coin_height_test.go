// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"errors"
	"testing"

	"dogego/chain"
	"dogego/wire"
)

// Core selects nCoinbaseMaturity with GetConsensus(coin.nHeight): a coinbase created before
// the 145000 Digishield fork keeps the 30-block rule even when spent after it. Mainnet block
// 145002 spends such a coin (212 deep) and is valid; spend-height lookup rejected it and
// froze UTXO replay at 145001.
func TestCheckTxInputsAtHeightMaturityUsesCoinHeight(t *testing.T) {
	var prev [32]byte
	prev[0] = 0xcb
	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: prev, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: []byte{0x51}}},
	}
	run := func(coinH, spendH int64) error {
		src := stubUtxoCoinSource{
			heights:  map[[36]byte]int64{outpointKey(prev, 0): coinH},
			coinbase: map[[36]byte]bool{outpointKey(prev, 0): true},
		}
		return CheckTxInputsAtHeight(spend, UtxoPrevOutView{Source: src}, spendH, chain.MainnetDogecoin)
	}
	// Pre-fork coin, post-fork spend, 212 deep (real block 145002 shape): mature (30 rule).
	if err := run(144_790, 145_002); err != nil {
		t.Fatalf("pre-145000 coinbase 212 deep must be spendable: %v", err)
	}
	// Pre-fork coin, still younger than 30: immature.
	if err := run(144_990, 145_002); !errors.Is(err, ErrCoinbaseImmature) {
		t.Fatalf("want immature for 12-deep coinbase, got %v", err)
	}
	// Post-fork coin keeps the 240 rule.
	if err := run(145_100, 145_100+212); !errors.Is(err, ErrCoinbaseImmature) {
		t.Fatalf("post-145000 coinbase 212 deep must be immature, got %v", err)
	}
	if err := run(145_100, 145_100+240); err != nil {
		t.Fatalf("post-145000 coinbase 240 deep must be mature: %v", err)
	}
}
