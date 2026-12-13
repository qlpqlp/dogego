// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"errors"
	"fmt"

	"dogego/chain"
	"dogego/wire"
)

// ErrCoinbaseImmature is returned when a spend uses a coinbase output before maturity.
var ErrCoinbaseImmature = errors.New("consensus: bad-txns-premature-spend-of-coinbase")

// coinbaseMaturityForCoin is Core's Params().GetConsensus(coin.nHeight).nCoinbaseMaturity:
// the maturity rule is chosen by the height the coinbase was created at, not the spend
// height. Using the spend height demanded 240 blocks for post-145000 spends of
// pre-145000 coinbases (valid on mainnet, e.g. block 145002) and froze UTXO replay.
func coinbaseMaturityForCoin(net chain.Network, coinHeight int64) int64 {
	m := LookupConsensus(net, coinHeight).CoinbaseMaturity
	if m <= 0 {
		return 30
	}
	return int64(m)
}

// CoinbaseFundingHeight returns the block height of a confirmed coinbase funding tx, if any.
func CoinbaseFundingHeight(index TxIndexer, journal HeaderChain, prevHash [32]byte) (height int64, isCoinbase bool, err error) {
	if index == nil || journal == nil {
		return 0, false, nil
	}
	txid := txidDisplayFromLE(prevHash)
	blockHash, txIdx, err := index.Lookup(txid)
	if err != nil {
		return 0, false, nil
	}
	if txIdx != 0 {
		return 0, false, nil
	}
	h, err := headerHeightForBlockHash(journal, blockHash)
	if err != nil {
		return 0, false, fmt.Errorf("coinbase maturity: block height: %w", err)
	}
	return h, true, nil
}

// CheckTxCoinbaseMaturity rejects spends of immature coinbase outputs (Core ConnectBlock / mempool).
func CheckTxCoinbaseMaturity(tx *wire.Tx, spendHeight int64, net chain.Network, index TxIndexer, journal HeaderChain) error {
	return CheckTxCoinbaseMaturityFromView(tx, spendHeight, net, nil, index, journal)
}

// CheckTxCoinbaseMaturityFromView uses UTXO confirmation heights when present so connect
// catch-up does not scan headers.bin / indexes/tx for every input (Core CCoins nHeight).
// ConnectBlock uses CheckTxInputsAtHeight instead; this remains for mempool admission when txindex is available.
func CheckTxCoinbaseMaturityFromView(tx *wire.Tx, spendHeight int64, net chain.Network, view PrevOutView, index TxIndexer, journal HeaderChain) error {
	if tx == nil || IsCoinbaseTx(tx) {
		return nil
	}
	for i := range tx.Vin {
		in := &tx.Vin[i]
		if IsNullOutpoint(in) {
			continue
		}
		if h, ok := utxoHeightFromView(view, in.PrevHash, in.PrevIdx); ok {
			maturity := coinbaseMaturityForCoin(net, h)
			if spendHeight-h >= maturity {
				continue
			}
			if prev, ok := view.Lookup(in.PrevHash, in.PrevIdx); ok && prev.Coinbase {
				return fmt.Errorf("%w (input %d, need %d blocks, have %d)", ErrCoinbaseImmature, i, maturity, spendHeight-h)
			}
		}
		if index == nil || journal == nil {
			continue
		}
		coinH, isCB, err := CoinbaseFundingHeight(index, journal, in.PrevHash)
		if err != nil {
			return fmt.Errorf("input %d: %w", i, err)
		}
		if !isCB {
			continue
		}
		if maturity := coinbaseMaturityForCoin(net, coinH); spendHeight-coinH < maturity {
			return fmt.Errorf("%w (input %d, need %d blocks, have %d)", ErrCoinbaseImmature, i, maturity, spendHeight-coinH)
		}
	}
	return nil
}
