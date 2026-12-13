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

func restoreDustLimits(t *testing.T) {
	t.Helper()
	soft, hard, discard := SoftDustLimitKoinu(), ConfiguredHardDustLimitKoinu(), DiscardThresholdKoinu()
	t.Cleanup(func() {
		softDustLimitKoinu.Store(soft)
		hardDustLimitKoinu.Store(hard)
		discardThresholdKoinu.Store(discard)
	})
}

func TestDogecoinDustFeeSkipsUnspendable(t *testing.T) {
	vout := []wire.TxOut{
		{Value: DefaultSoftDustLimitKoinu - 1, PkScript: fixtureP2PKHScript()},
		{Value: 0, PkScript: []byte{0x6a, 0x01, 0x00}},
		{Value: DefaultSoftDustLimitKoinu, PkScript: fixtureP2PKHScript()},
	}
	if got := DogecoinDustFee(vout, DefaultSoftDustLimitKoinu); got != DefaultSoftDustLimitKoinu {
		t.Fatalf("dust fee = %d, want one soft dust limit (OP_RETURN and at-limit outputs exempt)", got)
	}
}

// Test-only fixture: one 1 DOGE prevout spent to a 0.005 DOGE output plus change.
func TestCheckSoftDustFee(t *testing.T) {
	restoreDustLimits(t)
	var prev [32]byte
	prev[0] = 7
	view := stubPrevOutView{}
	view[outpointKey(prev, 0)] = PrevOut{Value: KoinuPerCoin, PkScript: fixtureP2PKHScript()}
	tx := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: prev, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout: []wire.TxOut{
			{Value: 500_000, PkScript: fixtureP2PKHScript()},
			{Value: KoinuPerCoin - 500_000 - 100_000, PkScript: fixtureP2PKHScript()},
		},
	}
	if err := CheckSoftDustFee(tx, view); !errors.Is(err, ErrSoftDustFee) || !errors.Is(err, ErrMinRelayFee) {
		t.Fatalf("0.001 DOGE fee with a soft dust output: want ErrSoftDustFee, got %v", err)
	}
	if MempoolRejectReason(ErrSoftDustFee) != "rate limited free transaction" {
		t.Fatalf("reject reason = %q", MempoolRejectReason(ErrSoftDustFee))
	}
	tx.Vout[1].Value -= DefaultSoftDustLimitKoinu
	if err := CheckSoftDustFee(tx, view); err != nil {
		t.Fatalf("fee covering the dust fee rejected: %v", err)
	}
	ApplyNodeDustLimits(400_000, 0, 0)
	tx.Vout[1].Value = KoinuPerCoin - 500_000 - 100_000
	if err := CheckSoftDustFee(tx, view); err != nil {
		t.Fatalf("output above a lowered -dustlimit must not pay dust fee: %v", err)
	}
}

func TestApplyNodeDustLimitsClampsDiscard(t *testing.T) {
	restoreDustLimits(t)
	ApplyNodeDustLimits(2_000_000, 200_000, 0)
	if SoftDustLimitKoinu() != 2_000_000 || ConfiguredHardDustLimitKoinu() != 200_000 {
		t.Fatalf("limits not applied: soft=%d hard=%d", SoftDustLimitKoinu(), ConfiguredHardDustLimitKoinu())
	}
	if DiscardThresholdKoinu() != 2_000_000 {
		t.Fatalf("discard threshold %d must be raised to the soft dust limit", DiscardThresholdKoinu())
	}
	if DefaultStandardPolicy().HardDustLimitKoinu != 200_000 {
		t.Fatalf("default standard policy must follow -harddustlimit")
	}
}
