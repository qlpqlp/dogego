// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"

	"dogego/applog"
	"dogego/chain"
	"dogego/store"
)

// maxParallelHeaderAssistPeers is how many extra outbound links race getheaders during
// deep header catch-up. Peers share one journal tip locator (Bitcoin P2P cannot stripe
// unknown height ranges); each link pulls the next ≤2000-header window without owning
// overlapping in-flight ranges beyond tip races the journal already dedupes.
const maxParallelHeaderAssistPeers = 8

// earlyChainSingleWriterMaxTip disables parallel header assist below this height. Early mainnet
// retarget windows and fast header batches race on one journal (false compressed-period rewinds and forks).
const earlyChainSingleWriterMaxTip int64 = 100_000

// shouldParallelHeaderAssist is false early in the chain (single-writer safety) and when
// bodies lag headers while the tip already matches the network. When the local tip trails
// peers hard, assist stays on so millions of headers are not gated on one dedicated link.
// peerHint is the best probed/handshake height (NetworkHeaderHeight is often 0 mid-IBD
// because NotePeerStartHeight rejects heights >2× local tip as implausible).
func shouldParallelHeaderAssist(j *store.HeaderJournal, bs *BlockStoreCtx, peerHint int32) bool {
	if j == nil {
		return false
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 1 || tip < earlyChainSingleWriterMaxTip {
		return false
	}
	// Unknown historical headers form one dependency chain. Racing several
	// getheaders streams only duplicates windows and makes replies stale against
	// the shared tip; btcd/ltcd keep one active historical sync peer.
	if deepHeaderCatchUp(tip) {
		return false
	}
	peerH := peerHint
	if bs != nil {
		if netH := bs.NetworkHeaderHeight(); netH > peerH {
			peerH = netH
		}
	}
	if bs != nil && BodiesBehindHeaders(bs) {
		if peerH > 0 && int64(peerH) > tip+headerCatchUpPeerLead {
			return true
		}
		// Mid-IBD SoftSeed/implausible gates can leave peerH=0 while tip is still
		// millions behind mainnet - keep racing headers until near assumevalid.
		if tip < headerIBDShortStallThrough {
			return true
		}
		return false
	}
	return true
}

// headerAssistSkipSet marks peers that must not run headers-only assist (dedicated header
// peer and optional primary body peer).
func headerAssistSkipSet(addrs ...string) map[string]struct{} {
	skip := make(map[string]struct{}, len(addrs))
	for _, a := range addrs {
		if a == "" {
			continue
		}
		skip[a] = struct{}{}
	}
	return skip
}

// StartParallelHeaderAssist launches headers-only getheaders loops on spare probed peers.
// Returns cancel and the set of peer addrs owned by assist (caller must not close them).
func StartParallelHeaderAssist(ctx context.Context, peers []headerSyncPeer, skip map[string]struct{}, p chain.Params, j *store.HeaderJournal, aux *store.HeaderAuxJournal, bs *BlockStoreCtx, raw *progressiveRawState, feed *PeerDiscoveryFeed, scorer *BlockPeerScorer, book *AddrBook) (context.CancelFunc, map[string]struct{}) {
	keep := make(map[string]struct{})
	peerHint := maxProbedPeerStartHeight(peers)
	if len(peers) < 2 || j == nil || !shouldParallelHeaderAssist(j, bs, peerHint) {
		return func() {}, keep
	}
	assistCtx, cancel := context.WithCancel(ctx)
	started := 0
	for _, peer := range peers {
		if started >= maxParallelHeaderAssistPeers {
			break
		}
		if peer.mw == nil {
			continue
		}
		if _, skipPeer := skip[peer.addr]; skipPeer {
			continue
		}
		started++
		keep[peer.addr] = struct{}{}
		go runHeaderAssistPeer(assistCtx, peer, p, j, aux, bs, raw, feed, scorer, book)
	}
	if started > 0 {
		applog.Line("headers", fmt.Sprintf("parallel header assist: %d extra peer(s) fetching headers (≤2000/batch each)", started))
	}
	return cancel, keep
}

func runHeaderAssistPeer(ctx context.Context, peer headerSyncPeer, p chain.Params, j *store.HeaderJournal, aux *store.HeaderAuxJournal, bs *BlockStoreCtx, raw *progressiveRawState, feed *PeerDiscoveryFeed, scorer *BlockPeerScorer, book *AddrBook) {
	defer closeHeaderSyncPeer(peer)
	err := DownloadHeaders(ctx, peer.mw, p, j, aux, nil, bs, 0, raw, peer.startHeight(), feed, true, scorer, book)
	if err != nil && ctx.Err() == nil {
		noteHeaderSyncPeerFailure(scorer, book, peer.addr, err)
		applog.Line("headers", fmt.Sprintf("header assist %s ended: %v", peer.addr, err))
	}
}
