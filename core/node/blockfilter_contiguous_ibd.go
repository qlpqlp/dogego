// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"dogego/store"
)

// blockFilterIndexMaxPerContiguousAdvance caps near-tip filter drip when bodies have caught headers.
const blockFilterIndexMaxPerContiguousAdvance = indexCatchUpBatchSize

// onContiguousAdvanceIndexFilters indexes BIP158 filters after contiguous raw advance.
// During body IBD, skip drip indexing (filter catch-up worker backfills from height 0 at low
// priority and yields to getdata) so the download path owns IO.
func onContiguousAdvanceIndexFilters(bs *BlockStoreCtx, lastFilter *int64, cont int64, j *store.HeaderJournal, raw *store.RawBlockStore, filters *store.BlockFilterIndex, txIx *store.TxIndex) {
	if lastFilter == nil || j == nil || raw == nil || cont < 0 {
		return
	}
	if BodiesBehindHeaders(bs) {
		// Catch-up worker owns [0..cont] progress; do not jump the watermark to tip.
		return
	}
	// Filter files read the same blk*.dat ConnectBlock is replaying. Leave them
	// until chainActive is close to the stored bodies.
	if bs != nil && bs.Utxo != nil && ConnectCatchUpLag(bs, bs.Utxo) > 512 {
		return
	}
	if filters == nil || txIx == nil {
		return
	}
	from := *lastFilter + 1
	if *lastFilter < 0 {
		from = 0
	}
	if cont >= from {
		to := cont
		if to-from+1 > blockFilterIndexMaxPerContiguousAdvance {
			to = from + blockFilterIndexMaxPerContiguousAdvance - 1
		}
		indexBlockFiltersRange(from, to, j, raw, filters, txIx)
		*lastFilter = to
		SetFilterIndexThrough(to)
		return
	}
	*lastFilter = cont
	SetFilterIndexThrough(cont)
}
