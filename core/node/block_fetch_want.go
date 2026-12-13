// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

// capFetchWantToHeaderTip keeps body getdata at or below the header journal.
// ContiguousRawHeight+1 at the live tip is the next unmined height; dropping
// peers that "cannot serve" it emptied the mesh (live: want 6385021 with
// headers still at 6385020).
func capFetchWantToHeaderTip(want, headerTip int64) int64 {
	if headerTip >= 0 && want > headerTip {
		return headerTip
	}
	return want
}

// blockFetchWantHeight returns the next block height forward IBD is trying to fetch.
func blockFetchWantHeight(bs *BlockStoreCtx) int64 {
	if bs == nil {
		return -1
	}
	h := bs.ContiguousRawHeight() + 1
	if h < 0 {
		return 0
	}
	tip := int64(-1)
	if bs.Journal != nil {
		if t, err := bs.Journal.TipHeight(); err == nil {
			tip = t
		}
	}
	return capFetchWantToHeaderTip(h, tip)
}
