// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"sync/atomic"

	"dogego/applog"
	"dogego/blockstats"
	"dogego/chain"
	"dogego/store"
)

var blockStatsIndexer atomic.Pointer[blockstats.Indexer]

// BlockStatsIndexer returns the running per-block statistics ring (nil until
// the full node has a raw block store).
func BlockStatsIndexer() *blockstats.Indexer {
	return blockStatsIndexer.Load()
}

// startBlockStatsIndexer opens blockstats.bin under the chain folder and keeps
// it current from stored bodies. It trickles while block download is busy.
func startBlockStatsIndexer(ctx context.Context, chainDir string, j *store.HeaderJournal, raw *store.RawBlockStore, p chain.Params, busy func() bool) {
	if j == nil || raw == nil || blockStatsIndexer.Load() != nil {
		return
	}
	x, err := blockstats.Open(chainDir, j, raw, p)
	if err != nil {
		applog.Line("index", "block statistics ring unavailable: "+err.Error())
		return
	}
	blockStatsIndexer.Store(x)
	have, window, tip := x.Coverage()
	applog.Line("index", fmt.Sprintf("block statistics ring armed (%d/%d recent heights indexed, tip %d; pools, fees, tx/day)", have, window, tip))
	go func() {
		defer func() {
			blockStatsIndexer.CompareAndSwap(x, nil)
			_ = x.Close()
		}()
		x.Run(ctx, busy)
	}()
}
