// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import "dogego/mempressure"

// catchUpNeedsForMempressure tells the RAM governor which pipelines are still
// short of the tip. Soft pressure keeps memory for those. The same rules run
// on Windows, macOS, and Linux: the governor reads Go's memory stats, not an
// OS-specific cache.
func catchUpNeedsForMempressure(bs *BlockStoreCtx, noTxIndex bool) mempressure.CatchUpNeeds {
	if bs == nil {
		return mempressure.CatchUpNeeds{}
	}
	var needs mempressure.CatchUpNeeds
	needs.Bodies = BodiesBehindHeaders(bs)
	if bs.Utxo != nil && ConnectCatchUpLag(bs, bs.Utxo) > connectBulkReplayMinLag {
		needs.UTXO = true
	}
	if bs.Journal == nil {
		return needs
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return needs
	}
	if peer := int64(bs.NetworkHeaderHeight()); peer > tip+headerCatchUpPeerLead {
		needs.Headers = true
	}
	if !noTxIndex {
		if through := TxIndexThrough(); through >= 0 && tip-through > connectBulkReplayMinLag {
			needs.Index = true
		}
	}
	if through := FilterIndexThrough(); through >= 0 && tip-through > connectBulkReplayMinLag {
		needs.Index = true
	}
	return needs
}
