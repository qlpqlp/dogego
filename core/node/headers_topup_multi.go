// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"sort"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/store"
	"dogego/wire"
)

// maxRelayHeaderTopUpPeers is how many connected relays get concurrent getheaders
// tip-follow (each replies with ≤2000 headers from the shared tip locator).
const maxRelayHeaderTopUpPeers = 16

// headerDeepCatchUpFanPeers is how many live peers are asked at once while the
// local header tip is still far behind the network. They share one locator, so
// the first honest reply advances the chain; the rest cover a silent peer.
const headerDeepCatchUpFanPeers = 8

// encodeGetHeadersToward is Core GETHEADERS(GetLocator(pindexBestHeader), hashStop).
// hashStop is the announced inv/sendheaders block when known; zero means "up to 2000".
func encodeGetHeadersToward(j *store.HeaderJournal, p chain.Params, hashStop [32]byte) ([]byte, error) {
	payload, _, err := encodeGetHeadersTowardRequest(j, p, hashStop)
	return payload, err
}

func encodeGetHeadersTowardRequest(j *store.HeaderJournal, p chain.Params, hashStop [32]byte) ([]byte, *HeaderRequestContext, error) {
	if j == nil {
		return nil, nil, fmt.Errorf("nil header journal")
	}
	entries, err := j.BuildBlockLocatorEntries(101)
	if err != nil {
		return nil, nil, err
	}
	loc := make([][32]byte, len(entries))
	req := &HeaderRequestContext{AnchorHeight: -1, LocatorHeight: make(map[[32]byte]int64, len(entries))}
	for i := range entries {
		loc[i] = entries[i].Hash
		req.LocatorHeight[entries[i].Hash] = entries[i].Height
		if i == 0 {
			req.AnchorHeight = entries[i].Height
			req.AnchorHash = entries[i].Hash
		}
	}
	payload, err := wire.EncodeGetHeaders(p.ProtocolVersion, loc, hashStop)
	return payload, req, err
}

// encodeGetHeadersTipContinuation matches btcd/ltcd IBD continuation after a headers
// batch: locator is only the best header hash, hashStop is zero. A full exponential
// locator lets peers rematch far behind the tip and resend already-stored windows
// (live: dedicated spun on "already-stored" at tip ~2.97M while network was at 6.39M
// until the session froze). Tip-only asks for headers strictly after the tip; if the
// tip is not on that peer, they answer from genesis and we rotate (btcd disconnects).
func encodeGetHeadersTipContinuation(j *store.HeaderJournal, p chain.Params) ([]byte, error) {
	payload, _, err := encodeGetHeadersTipContinuationRequest(j, p)
	return payload, err
}

// encodeGetHeadersTipContinuationToward is the tip-only locator with Core's
// hashStop=announced hash (inv.hash / orphan sendheaders). A peer still answers
// with up to 2000 headers after our tip; hashStop only bounds the reply when the
// announced block is within that window.
func encodeGetHeadersTipContinuationToward(j *store.HeaderJournal, p chain.Params, hashStop [32]byte) ([]byte, error) {
	payload, _, err := encodeGetHeadersTipContinuationRequestStop(j, p, hashStop)
	return payload, err
}

func encodeGetHeadersTipContinuationRequest(j *store.HeaderJournal, p chain.Params) ([]byte, *HeaderRequestContext, error) {
	return encodeGetHeadersTipContinuationRequestStop(j, p, [32]byte{})
}

func encodeGetHeadersTipContinuationRequestStop(j *store.HeaderJournal, p chain.Params, hashStop [32]byte) ([]byte, *HeaderRequestContext, error) {
	if j == nil {
		return nil, nil, fmt.Errorf("nil header journal")
	}
	tip, err := j.TipHeight()
	if err != nil {
		return nil, nil, err
	}
	tipHash, err := j.LastTipHash()
	if err != nil {
		return nil, nil, err
	}
	payload, err := wire.EncodeGetHeaders(p.ProtocolVersion, [][32]byte{tipHash}, hashStop)
	req := &HeaderRequestContext{
		AnchorHeight:  tip,
		AnchorHash:    tipHash,
		LocatorHeight: map[[32]byte]int64{tipHash: tip},
	}
	return payload, req, err
}

// encodeTopUpGetHeaders builds a getheaders payload from the local header journal tip.
// Deep catch-up uses btcd tip-continuation (single hash, open-ended). Near tip, use the
// full locator plus announced hashStop for Core tip-follow.
func encodeTopUpGetHeaders(j *store.HeaderJournal, p chain.Params) ([]byte, error) {
	if j != nil {
		tip, _ := j.TipHeight()
		if deepHeaderCatchUp(tip) {
			// Tip-only locator (btcd/ltcd), but keep Core's hashStop=last unknown
			// announced block: far ahead it does not bound the 2000-header reply.
			return encodeGetHeadersTipContinuationToward(j, p, announcedTipHashStop(j))
		}
		// A single announced hashStop makes the peer stop at that one block, so a
		// gap of several headers arrives one round-trip at a time. Open-ended
		// getheaders returns every header that peer has after our tip (up to 2000).
		if HeaderTipStaleNow(j) || headersBehindPeerTip(j, currentNetworkHeaderHint()) {
			return encodeGetHeadersToward(j, p, [32]byte{})
		}
	}
	return encodeGetHeadersToward(j, p, announcedTipHashStop(j))
}

// deepHeaderCatchUp is true when the local tip trails the best known network height
// by more than one getheaders window - open-ended locator sync, not tip-follow.
// Until past the early-IBD short-stall floor, always treat as deep even when the
// network-height hint is still 0 (live: hashStop tip-follow before NotePeerStartHeight).
func deepHeaderCatchUp(localTip int64) bool {
	if localTip < 0 {
		return false
	}
	if localTip < headerIBDShortStallThrough {
		return true
	}
	netH := currentNetworkHeaderHint()
	return netH > 0 && int64(netH) > localTip+2048
}

// currentNetworkHeaderHint is the best peer/network height available without blocking.
func currentNetworkHeaderHint() int32 {
	if bs := advertisedHeightSink.Load(); bs != nil {
		if h := bs.NetworkHeaderHeight(); h > 0 {
			return h
		}
	}
	if pm := livePeerMgr.Load(); pm != nil {
		return robustMaxStartHeight(pm.PeerStartHeights())
	}
	return 0
}

// RequestHeadersTopUp sends getheaders on an existing peer link. Replies are applied on that peer's read loop.
func RequestHeadersTopUp(w *MsgWriter, payload []byte) error {
	if w == nil || len(payload) == 0 {
		return nil
	}
	return w.Write("getheaders", payload)
}

// RelayAddrsOrdered returns up to limit connected relay peer addresses, best block-scorer rank first.
func (pm *PeerMgr) RelayAddrsOrdered(limit int) []string {
	if pm == nil || limit <= 0 {
		return nil
	}
	pm.mu.Lock()
	primary := pm.primary
	addrs := make([]string, 0, len(pm.sessions))
	for _, a := range pm.order {
		l, ok := pm.sessions[a]
		if !ok || l.primary || l.mw == nil {
			continue
		}
		addrs = append(addrs, a)
	}
	scorer := pm.blockScorer
	pm.mu.Unlock()
	if scorer != nil && len(addrs) > 1 {
		addrs = scorer.OrderCandidates(addrs, primary)
	}
	if len(addrs) > limit {
		addrs = addrs[:limit]
	}
	return addrs
}

func sessionKnownHeight(l *peerLink) int64 {
	if l == nil {
		return -1
	}
	if l.bestHeaderHeight > 0 {
		return l.bestHeaderHeight
	}
	if l.peer != nil && l.peer.StartHeight > 0 {
		return int64(l.peer.StartHeight)
	}
	return -1
}

// addrsForHeaderChase prefers connected peers that already advertised a height
// above the local journal, including the primary. Scorer order alone was asking
// short peers that only wanted our headers (live: fork-0 getheaders to us).
func (pm *PeerMgr) addrsForHeaderChase(localTip int64, limit int) []string {
	if pm == nil {
		return nil
	}
	type row struct {
		addr string
		h    int64
	}
	var ahead, rest []row
	pm.mu.Lock()
	for _, a := range pm.order {
		l := pm.sessions[a]
		if l == nil || l.mw == nil {
			continue
		}
		// A write to this socket just failed. Keep asking it and header top-up
		// never reaches a live peer (live: closed primary, tip frozen).
		if !l.lastDeadClose.IsZero() && time.Since(l.lastDeadClose) < 15*time.Second {
			continue
		}
		h := sessionKnownHeight(l)
		if h > localTip {
			ahead = append(ahead, row{a, h})
		} else {
			rest = append(rest, row{a, h})
		}
	}
	cursor := pm.headerChaseCursor
	pm.headerChaseCursor++
	pm.mu.Unlock()
	sort.Slice(ahead, func(i, j int) bool { return ahead[i].h > ahead[j].h })
	out := make([]string, 0, len(ahead)+len(rest))
	for _, r := range ahead {
		out = append(out, r.addr)
	}
	if len(out) == 0 {
		// Network tip is ahead but every live peer is at or behind our tip.
		// Asking those peers for getheaders cannot move us; return empty so
		// header recovery dials new addresses instead of spinning forever
		// (live: tip 6418808, connected peers at 6417808 / 6418727, network ~6418851).
		netH := currentNetworkHeaderHint()
		if netH > 0 && int64(netH) > localTip {
			return nil
		}
		for _, r := range rest {
			out = append(out, r.addr)
		}
	}
	return rotateHeaderChaseAddrs(out, limit, cursor)
}

// rotateHeaderChaseAddrs returns up to limit addresses, starting at a rotating
// offset so successive polls reach different peers. Taking the first N of a
// stable list meant the same few sockets were asked every round and a quiet
// subset of them froze the tip even with a dozen healthy relays connected.
// When limit covers the whole list the order is kept (best peers first).
func rotateHeaderChaseAddrs(addrs []string, limit, cursor int) []string {
	n := len(addrs)
	if n == 0 {
		return addrs
	}
	if limit <= 0 || limit >= n {
		return addrs
	}
	start := cursor % n
	if start < 0 {
		start = -start
	}
	out := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, addrs[(start+i)%n])
	}
	return out
}

// RequestHeadersTopUpFromRelays asks connected peers for headers (Core: compare tips from several outbound links).
// Header batches are validated (including chain-work reorg rules) on each peer read loop.
func (pm *PeerMgr) RequestHeadersTopUpFromRelays(p chain.Params, j *store.HeaderJournal, limit int) int {
	if pm == nil || j == nil {
		return 0
	}
	if limit <= 0 {
		limit = maxRelayHeaderTopUpPeers
	}
	tip := int64(-1)
	if j != nil {
		tip, _ = j.TipHeight()
	}
	if deepHeaderCatchUp(tip) {
		// Tip-continuation only (encodeTopUpGetHeaders). Never return 0 while owned -
		// a wedged dedicated session previously silenced the whole mesh (live: tip ~3.38M
		// frozen vs peer ~6.39M with 0 relay getheaders). One peer is not enough:
		// that socket is often the block-download primary and getheaders stalls
		// (live: header tip frozen at 996000 while peers advertise ~6.4M).
		if limit < headerDeepCatchUpFanPeers {
			limit = headerDeepCatchUpFanPeers
		}
	}
	if HeaderTipStaleNow(j) && limit < 32 {
		if !deepHeaderCatchUp(tip) {
			limit = 32
		}
	}
	payload, err := encodeTopUpGetHeaders(j, p)
	if err != nil {
		return 0
	}
	addrs := pm.addrsForHeaderChase(tip, limit)
	sent := 0
	for _, addr := range addrs {
		mw := pm.LinkByAddr(addr)
		if mw == nil {
			continue
		}
		if err := RequestHeadersTopUp(mw, payload); err != nil {
			applog.Line("headers", fmt.Sprintf("relay header top-up %s: %v", addr, err))
			if isPermanentFetchErr(err) {
				pm.FailPeerLink(addr)
			}
			continue
		}
		sent++
	}
	return sent
}
