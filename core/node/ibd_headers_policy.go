// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

// ShouldDeferInboundHeaders is true when extending the header chain would outrun block
// download (Core prioritizes block bodies during forward IBD).
func ShouldDeferInboundHeaders(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil {
		return false
	}
	if !BodiesBehindHeaders(bs) {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 1 {
		return false
	}
	return ShouldDeferTipBackfill(tip, bs.ContiguousRawHeight())
}

// ShouldDropInboundHeaders is always false. Handshake nStartingHeight is a snapshot,
// so treating "peer height <= local tip" as "this headers message cannot extend us"
// froze mining tip-follow (peers still sendheaders of new blocks). ApplyHeadersMessage
// already rejects junk and duplicates.
func ShouldDropInboundHeaders(bs *BlockStoreCtx, peerStart int32) bool {
	_ = bs
	_ = peerStart
	return false
}

// announceMaxConnectLag is how far chainActive may trail stored bodies and still
// relay connected blocks (Core: no announces while IsInitialBlockDownload).
const announceMaxConnectLag = 16

// ShouldAnnounceConnectedBlocks reports whether to relay inv for newly connected blocks.
func ShouldAnnounceConnectedBlocks(bs *BlockStoreCtx) bool {
	if bs == nil || bs.Journal == nil {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 1 {
		return false
	}
	if ShouldDeferTipBackfill(tip, bs.ContiguousRawHeight()) {
		return false
	}
	// Bodies at the tip but chainActive replaying history: every historical block
	// was sent as cmpctblock + inv to every peer with a blocking write on the
	// connect thread (live: 39% of connect time, and multi-second stalls on
	// peers that stopped reading).
	if bs.Utxo != nil && ConnectCatchUpLag(bs, bs.Utxo) > announceMaxConnectLag {
		return false
	}
	return true
}
