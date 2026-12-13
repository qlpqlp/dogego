// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"fmt"
	"sync/atomic"

	"dogego/wire"
)

const (
	// DefaultSoftDustLimitKoinu matches Core DEFAULT_DUST_LIMIT (RECOMMENDED_MIN_TX_FEE, 0.01 DOGE).
	DefaultSoftDustLimitKoinu int64 = KoinuPerCoin / 100
	// DefaultDiscardThresholdKoinu matches Core DEFAULT_DISCARD_THRESHOLD (0.01 DOGE).
	DefaultDiscardThresholdKoinu int64 = KoinuPerCoin / 100
)

// ErrSoftDustFee is returned when a tx does not pay the min relay fee plus the soft dust fee
// (Core GetDogecoinMinRelayFee; rejected as "rate limited free transaction" with -limitfreerelay=0).
var ErrSoftDustFee = fmt.Errorf("%w: soft dust fee not met", ErrMinRelayFee)

var (
	softDustLimitKoinu    atomic.Int64
	hardDustLimitKoinu    atomic.Int64
	discardThresholdKoinu atomic.Int64
)

func init() {
	softDustLimitKoinu.Store(DefaultSoftDustLimitKoinu)
	hardDustLimitKoinu.Store(HardDustLimitKoinu)
	discardThresholdKoinu.Store(DefaultDiscardThresholdKoinu)
}

// SoftDustLimitKoinu returns the configured soft dust limit (Core nDustLimit).
func SoftDustLimitKoinu() int64 { return softDustLimitKoinu.Load() }

// ConfiguredHardDustLimitKoinu returns the configured hard dust limit (Core nHardDustLimit).
func ConfiguredHardDustLimitKoinu() int64 { return hardDustLimitKoinu.Load() }

// DiscardThresholdKoinu returns the wallet discard threshold (Core CWallet::discardThreshold).
func DiscardThresholdKoinu() int64 { return discardThresholdKoinu.Load() }

// ApplyNodeDustLimits applies Core -dustlimit / -harddustlimit / -discardthreshold (koinu; 0 = keep default).
// The discard threshold is raised to the soft dust limit when lower, so wallet change never pays the dust fee.
func ApplyNodeDustLimits(softDust, hardDust, discard int64) {
	if softDust > 0 {
		softDustLimitKoinu.Store(softDust)
	}
	if hardDust > 0 {
		hardDustLimitKoinu.Store(hardDust)
	}
	if discard > 0 {
		discardThresholdKoinu.Store(discard)
	}
	if d, s := discardThresholdKoinu.Load(), softDustLimitKoinu.Load(); d < s {
		discardThresholdKoinu.Store(s)
	}
}

// OutputBelowLimit matches Core CTxOut::IsDust(limit): unspendable outputs are never dust.
func OutputBelowLimit(out wire.TxOut, limit int64) bool {
	if IsUnspendableScript(out.PkScript) {
		return false
	}
	return out.Value < limit
}

// DogecoinDustFee adds limit for each spendable output below limit (Core GetDogecoinDustFee).
func DogecoinDustFee(vout []wire.TxOut, limit int64) int64 {
	if limit <= 0 {
		return 0
	}
	var fee int64
	for i := range vout {
		if OutputBelowLimit(vout[i], limit) {
			fee += limit
		}
	}
	return fee
}

// CheckSoftDustFee rejects txs with soft-dust outputs whose own fee is below
// min relay fee + DogecoinDustFee (Core AcceptToMemoryPool free-tx limiter).
func CheckSoftDustFee(tx *wire.Tx, view PrevOutView) error {
	if tx == nil {
		return nil
	}
	dustFee := DogecoinDustFee(tx.Vout, SoftDustLimitKoinu())
	if dustFee == 0 {
		return nil
	}
	fee, err := TxFee(tx, view)
	if err != nil {
		return err
	}
	sz := len(tx.SerializeForHash())
	need := FeeForSize(MinRelayTxFeePerKB(), sz) + dustFee
	if fee < need {
		return fmt.Errorf("%w: have %d need %d (%d dust fee) for %d bytes", ErrSoftDustFee, fee, need, dustFee, sz)
	}
	return nil
}
