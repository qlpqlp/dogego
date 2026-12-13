// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"sync/atomic"

	"dogego/consensus"
	"dogego/mempool"
	"dogego/wire"
)

// mempoolSweepStore is the live chain, set once the block store exists.
// The mempool ticker sweeps it even when the primary read loop is busy.
var mempoolSweepStore atomic.Pointer[BlockStoreCtx]

// dropMempoolTxsAlreadyInChain removes pooled and orphan txs that Core would
// have dropped in removeForBlock: the txid is already confirmed, or (once
// chainActive matches the header tip) an input is spent in the UTXO set.
// A stale first-seen entry otherwise stays forever and rejects the live
// mempool as a BIP125 conflict.
func dropMempoolTxsAlreadyInChain(bs *BlockStoreCtx, pool *mempool.Pool, orphans *mempool.OrphanPool) int {
	if bs == nil || bs.TxIndex == nil {
		return 0
	}
	ix := bs.TxIndex
	n := 0
	if pool != nil && pool.Count() > 0 {
		ids, err := pool.RawMemPoolTxIDs()
		if err == nil {
			var spend *consensus.UtxoChainSpendView
			if bs.Utxo != nil && bs.Journal != nil {
				if tip, terr := bs.Journal.TipHeight(); terr == nil && bs.Utxo.TipHeight() >= tip && tip >= 0 {
					spend = consensus.NewUtxoChainSpendView(bs.Utxo, bs.Journal, bs.Raw, ix)
				}
			}
			for _, id := range ids {
				if !pool.ContainsTxID(id) {
					continue
				}
				if _, _, lerr := ix.Lookup(id); lerr == nil {
					if cluster, rerr := pool.RemoveCluster(id); rerr == nil && len(cluster) > 0 {
						n += len(cluster)
					}
					continue
				}
				if spend == nil {
					continue
				}
				raw, gerr := pool.GetRawByTxID(id)
				if gerr != nil {
					continue
				}
				tx, derr := wire.DeserializeTx(raw)
				if derr != nil || tx == nil {
					continue
				}
				for i := range tx.Vin {
					in := &tx.Vin[i]
					if consensus.IsNullOutpoint(in) {
						continue
					}
					spent, serr := spend.OutpointSpent(in.PrevHash, in.PrevIdx)
					if serr != nil || !spent {
						continue
					}
					if cluster, rerr := pool.RemoveCluster(id); rerr == nil && len(cluster) > 0 {
						n += len(cluster)
					}
					break
				}
			}
		}
	}
	if orphans != nil && orphans.Count() > 0 {
		for _, id := range orphans.SnapshotIDs(0) {
			if _, _, lerr := ix.Lookup(id); lerr == nil {
				orphans.Remove(id)
				n++
			}
		}
	}
	return n
}
