// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"dogego/applog"
	"dogego/pow"
	"dogego/store"
)

// connectErrNeedsTxIndexRepair reports connect failures that often clear after sparse/lag txindex repair.
func connectErrNeedsTxIndexRepair(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "missing funding height") ||
		strings.Contains(s, "funding height:")
}

func blockStoreChainDir(bs *BlockStoreCtx) string {
	if bs == nil {
		return ""
	}
	if bs.Raw != nil {
		return filepath.Dir(bs.Raw.Dir())
	}
	if bs.TxIndex != nil {
		// indexes/tx → chain datadir
		return filepath.Dir(filepath.Dir(bs.TxIndex.RootDir()))
	}
	return ""
}

var (
	frontierIndexedMu sync.Mutex
	frontierIndexedTx *store.TxIndex
	frontierIndexedLo int64 = -1
	frontierIndexedHi int64 = -2
)

// forceIndexAroundConnectTip indexes a small height window around chainActive so
// ConnectBlock can resolve funding heights without a full reindextx. Bypasses the
// "defer until connect catches up" gate that otherwise deadlocks IBD.
func forceIndexAroundConnectTip(bs *BlockStoreCtx, window int64) int {
	if bs == nil || bs.Journal == nil || bs.Raw == nil || bs.TxIndex == nil || window <= 0 {
		return 0
	}
	tip := int64(-1)
	if bs.Utxo != nil {
		tip = bs.Utxo.TipHeight()
	}
	if tip < 0 {
		return 0
	}
	from := tip - window
	if from < 0 {
		from = 0
	}
	to := tip + 1
	cont := bs.ContiguousRawHeight()
	if cont >= 0 && to > cont {
		to = cont
	}
	// The window barely moves between consecutive connect errors; reindexing
	// all of it each time repeated the same ~500 block writes per error.
	frontierIndexedMu.Lock()
	if frontierIndexedTx == bs.TxIndex && from >= frontierIndexedLo && from <= frontierIndexedHi+1 {
		from = frontierIndexedHi + 1
		frontierIndexedHi = max(frontierIndexedHi, to)
	} else {
		frontierIndexedTx, frontierIndexedLo, frontierIndexedHi = bs.TxIndex, from, to
	}
	frontierIndexedMu.Unlock()
	n := 0
	for h := from; h <= to; h++ {
		h80, err := bs.Journal.ReadHeaderAt(h)
		if err != nil {
			continue
		}
		id := pow.BlockHashLE(h80)
		raw, err := bs.Raw.Get(id)
		if err != nil || len(raw) < 80 {
			continue
		}
		// Index via TxIndex directly: Raw.IndexStoredBlock no-ops unless EnableTxIndexing
		// was wired (tests and some boot paths only keep bs.TxIndex).
		if err := bs.TxIndex.IndexBlock(id, raw); err != nil {
			continue
		}
		n++
	}
	return n
}

// maybeRepairTxIndexOnConnectErr indexes the connect frontier when funding-height
// lookups fail. Full reindextx stays deferred during deep connect lag.
func maybeRepairTxIndexOnConnectErr(bs *BlockStoreCtx, err error) {
	if !connectErrNeedsTxIndexRepair(err) {
		return
	}
	if n := forceIndexAroundConnectTip(bs, 512); n > 0 {
		applog.Line("block", "tx index frontier repair: indexed "+strconv.Itoa(n)+" block(s) around chainActive for funding heights")
	}
	// During deep connect lag, full reindextx stays deferred. Soft UTXO rewind handles
	// the common case (coin missing from chainstate after an interrupted flush).
}

// isConnectStallErr is the SyncUtxoCache stall after bodies are stored but chainActive lags.
func isConnectStallErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "connect stalled at height")
}

var (
	lastConnectStallRepairMu   sync.Mutex
	lastConnectStallRepairTime time.Time
)

// maybeRepairTxIndexOnConnectStall attempts sparse repair when catch-up reports a connect stall,
// strictly debounced so routine connect pauses do not hammer disk or index checks.
func maybeRepairTxIndexOnConnectStall(bs *BlockStoreCtx, err error) {
	if !isConnectStallErr(err) {
		return
	}
	lastConnectStallRepairMu.Lock()
	if time.Since(lastConnectStallRepairTime) < 15*time.Minute {
		lastConnectStallRepairMu.Unlock()
		return
	}
	lastConnectStallRepairTime = time.Now()
	lastConnectStallRepairMu.Unlock()

	chainDir := blockStoreChainDir(bs)
	if chainDir == "" {
		return
	}
	maybeRepairTxIndex(chainDir, bs, 1)
}
