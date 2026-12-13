// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"

	"dogego/applog"
	"dogego/mempool"
	"dogego/pow"
)

// pruneMempoolAgainstUnconnectedBodies removes accepted-pool txs that already sit in
// stored block bodies between chainActive and the contiguous tip.
//
// Mempool inventory is allowed while chainActive lags by up to MempoolTipSlackBlocks
// (~1 day of Dogecoin blocks). Bodies in that window were Put earlier (often while the
// pool was empty/suppressed), so Put-time prune does not run again. Without this sweep,
// BIP35/inv refill the pool with txs explorers already show as confirmed, and
// getmempoolinfo.size stays high until ConnectBlock catches up.
//
// Returns the number of RemoveForBlockRaw calls that removed at least one tx.
func pruneMempoolAgainstUnconnectedBodies(bs *BlockStoreCtx, pool *mempool.Pool) int {
	if bs == nil || pool == nil || bs.Journal == nil || bs.Raw == nil || bs.Utxo == nil {
		return 0
	}
	if pool.Count() == 0 {
		return 0
	}
	active := bs.Utxo.TipHeight()
	if active < 0 {
		return 0
	}
	cont := bs.EffectiveContiguousForIBD(-1)
	if cont <= active {
		return 0
	}
	// Cap work: tip-follow only. Never scan the full MempoolTipSlackBlocks window with
	// GetByContiguousHeight (that re-reads every blk*.dat from genesis per height).
	const maxSweep = int64(256)
	maxH := cont
	if lag := maxH - active; lag > maxSweep {
		maxH = active + maxSweep
	}
	removedCalls := 0
	for h := active + 1; h <= maxH; h++ {
		id, err := bs.Journal.HashAt(h)
		if err != nil {
			continue
		}
		raw, err := bs.Raw.Get(id)
		if err != nil || len(raw) < 80 {
			continue
		}
		if got := pow.BlockHashLE(raw[:80]); got != id {
			continue
		}
		if n := pool.RemoveForBlockRaw(raw); len(n) > 0 {
			removedCalls++
		}
		if pool.Count() == 0 {
			break
		}
	}
	if removedCalls > 0 {
		applog.Line("mempool", fmt.Sprintf(
			"pruned confirmed txs from %d stored block(s) still ahead of chainActive (height %d → %d)",
			removedCalls, active+1, maxH))
	}
	return removedCalls
}
