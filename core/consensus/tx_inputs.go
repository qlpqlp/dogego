// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"fmt"

	"dogego/chain"
	"dogego/wire"
)

// CheckTxInputs verifies prevouts exist and input values cover outputs (Core Consensus::CheckTxInputs).
func CheckTxInputs(tx *wire.Tx, view PrevOutView) error {
	_, err := checkTxInputsAtHeight(tx, view, 0, 0, false)
	return err
}

// CheckTxInputsAtHeight is ConnectBlock's CheckTxInputs: values, fees, and coinbase maturity from the UTXO view.
func CheckTxInputsAtHeight(tx *wire.Tx, view PrevOutView, spendHeight int64, net chain.Network) error {
	_, err := checkTxInputsAtHeight(tx, view, spendHeight, net, true)
	return err
}

func checkTxInputsAtHeight(tx *wire.Tx, view PrevOutView, spendHeight int64, net chain.Network, enforceMaturity bool) (int64, error) {
	if tx == nil || IsCoinbaseTx(tx) {
		return 0, nil
	}
	if view == nil {
		return 0, fmt.Errorf("bad-txns: inputs unavailable")
	}
	checkMaturity := enforceMaturity && spendHeight > 0
	var inSum int64
	for i := range tx.Vin {
		prev, ok := view.Lookup(tx.Vin[i].PrevHash, tx.Vin[i].PrevIdx)
		if !ok {
			return 0, fmt.Errorf("bad-txns: inputs unavailable")
		}
		if prev.Coinbase && checkMaturity {
			maturity := coinbaseMaturityForCoin(net, prev.Height)
			if spendHeight-prev.Height < maturity {
				return 0, fmt.Errorf("%w (input %d, need %d blocks, have %d)", ErrCoinbaseImmature, i, maturity, spendHeight-prev.Height)
			}
		}
		if prev.Value < 0 || prev.Value > MaxMoney {
			return 0, fmt.Errorf("bad-txns-inputvalues-outofrange")
		}
		inSum += prev.Value
		if inSum < 0 || inSum > MaxMoney {
			return 0, fmt.Errorf("bad-txns-inputvalues-outofrange")
		}
	}
	var outSum int64
	for _, o := range tx.Vout {
		outSum += o.Value
	}
	if inSum < outSum {
		return 0, fmt.Errorf("bad-txns-in-belowout")
	}
	fee := inSum - outSum
	if fee < 0 {
		return 0, fmt.Errorf("bad-txns-fee-negative")
	}
	return fee, nil
}
