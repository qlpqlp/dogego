// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"errors"
	"testing"

	"dogego/wire"
)

// Test-only fixture: a 0.1 DOGE P2PKH output under a 1 DOGE/kB rolling mempool minimum.
func TestCheckStandardDustIgnoresRollingMinFee(t *testing.T) {
	tx := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{1}, PrevIdx: 0, Sequence: 0xffffffff, Script: []byte{0x00}}},
		Vout:    []wire.TxOut{{Value: KoinuPerCoin / 10, PkScript: fixtureP2PKHScript()}},
	}
	adm := MempoolAdmission{MinRelayFeePerKB: KoinuPerCoin}
	if err := adm.CheckStandard(tx); err != nil {
		t.Fatalf("0.1 DOGE output rejected under a high rolling min fee: %v", err)
	}
	tx.Vout[0].Value = HardDustLimitKoinu - 1
	if err := adm.CheckStandard(tx); err == nil || !errors.Is(err, ErrNonStandardTx) {
		t.Fatalf("output below hard dust limit must stay dust, got %v", err)
	}
}
