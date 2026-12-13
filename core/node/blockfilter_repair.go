// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"strconv"

	"dogego/applog"
	"dogego/store"
)

func maybeRepairBlockFilters(j *store.HeaderJournal, chainDir string, minRawBlocks int, index store.BlockFilterIndexer) {
	maybeRepairBlockFiltersWithStore(j, chainDir, nil, nil, minRawBlocks, index)
}

func maybeRepairBlockFiltersWithStore(j *store.HeaderJournal, chainDir string, raw *store.RawBlockStore, filters *store.BlockFilterIndex, minRawBlocks int, index store.BlockFilterIndexer) {
	if j == nil || (chainDir == "" && raw == nil) || minRawBlocks <= 0 || index == nil {
		return
	}
	rep, ran, err := store.RepairBlockFiltersIfLagWithStore(j, chainDir, raw, filters, minRawBlocks, index)
	if err != nil {
		applog.Line("block", "block filter repair: "+err.Error())
		return
	}
	if ran {
		applog.Line("block", "block filter repair: indexed "+strconv.Itoa(rep.BlocksIndexed)+" block(s)")
	}
}

// repairBlockFiltersBehindCatchUp fills filter holes below the catch-up watermarks
// on a running node. Heights above them belong to the catch-up worker.
func repairBlockFiltersBehindCatchUp(j *store.HeaderJournal, raw *store.RawBlockStore, filters *store.BlockFilterIndex, txIx *store.TxIndex, index store.BlockFilterIndexer) {
	if j == nil || raw == nil || filters == nil || txIx == nil || index == nil {
		return
	}
	through := filterRepairCeiling(filters.IndexedThrough(), txIx.IndexedThrough())
	if through < 0 {
		return
	}
	rep, err := store.RepairBlockFiltersThrough(j, raw, filters, through, index)
	if err != nil {
		applog.Line("block", "block filter repair: "+err.Error())
		return
	}
	if rep.BlocksIndexed > 0 {
		applog.Line("block", "block filter repair: indexed "+strconv.Itoa(rep.BlocksIndexed)+" block(s) through height "+strconv.FormatInt(through, 10))
	}
}

// filterRepairCeiling is the highest height whose filter can be built: filters need
// every prevout in the tx index, and the filter catch-up owns heights above its watermark.
func filterRepairCeiling(filterThrough, txThrough int64) int64 {
	if filterThrough < txThrough {
		return filterThrough
	}
	return txThrough
}
