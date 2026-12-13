// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"strings"
	"sync/atomic"

	"dogego/wire"
)

// advertisedHeightSink is the live BlockStore used to record the best peer start height
// from every successful handshake (probe, assist, relay), not only SetNetworkTimeSource.
var advertisedHeightSink atomic.Pointer[BlockStoreCtx]

// livePeerMgr is the running peer mesh. Header and body tip chase use it when the
// caller only has the socket that just spoke (dedicated getheaders, assist, inv).
var livePeerMgr atomic.Pointer[PeerMgr]

// SetLivePeerMgr wires the process peer manager for multi-peer tip chase.
func SetLivePeerMgr(pm *PeerMgr) {
	livePeerMgr.Store(pm)
}

func currentLivePeerMgr(pm *PeerMgr) *PeerMgr {
	if pm != nil {
		return pm
	}
	return livePeerMgr.Load()
}

// SetAdvertisedHeightSink wires the node BlockStore so version handshakes update headers-first gating.
func SetAdvertisedHeightSink(bs *BlockStoreCtx) {
	advertisedHeightSink.Store(bs)
}

// plausiblePeerStartHeight rejects cartoon nStartingHeight (wrong network / garbage),
// not a real mainnet tip while we are mid-IBD. The old 2×localTip / tip+1M gates
// treated 6.3M as impossible at local tip 2.7M, so NetworkHeaderHeight stayed 0 and
// header recovery deferred forever once bodies lagged by 10k (live tip plateaus).
func plausiblePeerStartHeight(h int32, localTip int64) bool {
	if h <= 0 {
		return false
	}
	if h > 50_000_000 {
		return false
	}
	if localTip < headerFirstPlausibleTipFloor {
		return true
	}
	// Mid-IBD: allow a full mainnet tip (several million ahead). Near the live tip,
	// tighten so a 13M junk handshake cannot look like the network.
	maxLead := int64(10_000_000)
	if localTip >= 5_000_000 {
		maxLead = headerFirstImplausibleAbsLead
	}
	if int64(h) > localTip+maxLead {
		return false
	}
	return true
}

// robustMaxStartHeight drops one outlier that is more than 2x the next-best height,
// but never while the cluster itself is still mid-IBD. A lone mainnet tip (~6.39M)
// among peers stuck near a plateau (~3.2M) must win: the 2× rule otherwise discarded
// the only honest height and froze catch-up as "mesh already at tip".
func robustMaxStartHeight(hs []int32) int32 {
	var max, second int32
	for _, h := range hs {
		if h <= 0 {
			continue
		}
		if h > max {
			second = max
			max = h
		} else if h > second {
			second = h
		}
	}
	if second >= headerIBDShortStallThrough &&
		second >= headerFirstPlausibleTipFloor &&
		int64(max) > int64(second)*int64(headerFirstImplausibleFactor) {
		return second
	}
	return max
}

func observeAdvertisedStartHeight(dv *wire.DecodedVersion) {
	if dv == nil || dv.StartHeight <= 0 {
		return
	}
	if altcoinUserAgent(strings.ToLower(dv.UserAgent)) != "" {
		return
	}
	if bs := advertisedHeightSink.Load(); bs != nil {
		bs.NotePeerStartHeight(dv.StartHeight)
	}
}
