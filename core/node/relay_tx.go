// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"dogego/applog"
	"dogego/bloom"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/store"
	"dogego/wire"
	"fmt"
)

// RelayTxToPeer advertises a tx via inv(MSG_TX) when it meets the peer's feefilter (Core inv relay)
// and optional BIP37 bloom / relaytxes constraints.
func RelayTxToPeer(mw *MsgWriter, raw []byte, peerFeeFilter uint64, pool *mempool.Pool, txIx *store.TxIndex, rawBlocks *store.RawBlockStore) error {
	return RelayTxToPeerBloom(mw, raw, peerFeeFilter, nil, true, pool, nil, txIx, rawBlocks)
}

// RelayTxToPeerWithUtxo is RelayTxToPeer using the chain UTXO cache for fee rate.
// Confirmed inputs are not in the mempool. Core stores the fee at accept time and
// still sends inv. Looking only at the mempool left wallet sends accepted locally
// and never announced, so Core and MemeTracker never saw them.
func RelayTxToPeerWithUtxo(mw *MsgWriter, raw []byte, peerFeeFilter uint64, pool *mempool.Pool, utxo consensus.UtxoOutpointSource, txIx *store.TxIndex, rawBlocks *store.RawBlockStore) error {
	return RelayTxToPeerBloom(mw, raw, peerFeeFilter, nil, true, pool, utxo, txIx, rawBlocks)
}

// RelayTxToPeerBloom is RelayTxToPeer with BIP37 bloom + fRelay gating.
func RelayTxToPeerBloom(mw *MsgWriter, raw []byte, peerFeeFilter uint64, f *bloom.Filter, relayTxes bool, pool *mempool.Pool, utxo consensus.UtxoOutpointSource, txIx *store.TxIndex, rawBlocks *store.RawBlockStore) error {
	if mw == nil || len(raw) == 0 {
		return nil
	}
	if !relayTxes {
		return nil
	}
	tx, err := wire.DeserializeTx(raw)
	if err != nil {
		return err
	}
	if f != nil && !f.IsEmpty() && !bloom.MatchRelevantTx(f, tx) {
		return nil
	}
	view := consensus.AdmissionPrevOutViewWithUtxo(pool, utxo, txIx, rawBlocks)
	rate, ok := consensus.TxFeeRateKoinuPerKB(tx, raw, view)
	if !ok {
		inPool := pool != nil && pool.ContainsTxID(mempool.TxIDDisplayHex(tx.TxHash()))
		if !inPool {
			applog.Line("mempool", "tx relay skipped: fee rate unknown (missing prevouts)")
			return nil
		}
		// Already accepted. Announce it. Peers still apply their own policy on getdata.
		applog.Debugf("mempool", "tx relay fee unknown for %s; announcing inv because it is in the local mempool", mempool.TxIDDisplayHex(tx.TxHash()))
		rate = peerFeeFilter
	}
	if !consensus.MeetsPeerFeeFilter(rate, peerFeeFilter) {
		applog.Line("mempool", fmt.Sprintf("tx relay skipped: feerate %d < peer feefilter %d koinu/kB", rate, peerFeeFilter))
		return nil
	}
	body, err := wire.EncodeInvPayload([]wire.InvEntry{{Type: wire.InvTypeTx, Hash: tx.TxHash()}})
	if err != nil {
		return err
	}
	return mw.Write("inv", body)
}
