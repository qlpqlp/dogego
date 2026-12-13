// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"math"
	"sync/atomic"
)

// advertisedVersionStartHeight is nStartingHeight in our version message.
// Core uses chainActive.Height(); peers that see 0 treat the node as IBD and
// often withhold mempool inv.
var advertisedVersionStartHeight atomic.Int32

// SetAdvertisedVersionStartHeight publishes the local chain height for new handshakes.
func SetAdvertisedVersionStartHeight(h int64) {
	advertisedVersionStartHeight.Store(clampStartHeight(h))
}

// AdvertisedVersionStartHeight is the nStartingHeight sent in version.
func AdvertisedVersionStartHeight() int32 {
	return advertisedVersionStartHeight.Load()
}

func clampStartHeight(h int64) int32 {
	if h < 1 {
		return 0
	}
	if h > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(h)
}

// AdvertisedVersionHeight is chainActive when the UTXO cache exists, else the header tip.
func (c *BlockStoreCtx) AdvertisedVersionHeight() int32 {
	if c == nil {
		return AdvertisedVersionStartHeight()
	}
	if c.Utxo != nil {
		if h := c.Utxo.TipHeight(); h > 0 {
			return clampStartHeight(h)
		}
	}
	if c.Journal != nil {
		if h, err := c.Journal.TipHeight(); err == nil && h > 0 {
			return clampStartHeight(h)
		}
	}
	return AdvertisedVersionStartHeight()
}

func (pm *PeerMgr) refreshAdvertisedVersionHeight() {
	if pm == nil || pm.relayEnv.BlockStore == nil {
		return
	}
	SetAdvertisedVersionStartHeight(int64(pm.relayEnv.BlockStore.AdvertisedVersionHeight()))
}
