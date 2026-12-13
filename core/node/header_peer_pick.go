// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/p2p"
	"dogego/wire"
)

const (
	// Probe enough links for dedicated header + primary bodies + parallel header assist.
	headerSyncPeerProbeMax         = 12                     // handshakes collected during the first-peer grace
	headerSyncPeerProbeDials       = 64                     // max TCP attempts if nobody answers
	headerSyncPeerProbeConcurrency = 12                     // parallel dials during startup probe
	headerSyncProbeFreshCap        = 80                     // prefer DNS/fixed seeds before walking entire score file
	headerSyncPeerProbeMinReady    = 6                      // collect assist pool before canceling in-flight dials
	headerSyncPeerProbeFirstGrace  = 1500 * time.Millisecond // keep racing peers for assist pool after minReady
)

// headerSyncPeer is a handshaked outbound peer candidate for headers-first sync.
type headerSyncPeer struct {
	addr string
	conn net.Conn
	mw   *MsgWriter
	ctr  *netByteCounter
	dv   *wire.DecodedVersion
}

func (p headerSyncPeer) startHeight() int32 {
	if p.dv == nil {
		return 0
	}
	return p.dv.StartHeight
}

func maxProbedPeerStartHeight(peers []headerSyncPeer) int32 {
	var m int32
	for i := range peers {
		if h := peers[i].startHeight(); h > m {
			m = h
		}
	}
	return m
}

func closeHeaderSyncPeer(p headerSyncPeer) {
	if p.conn != nil {
		_ = p.conn.Close()
	}
}

func collectSpareHeaderSyncPeers(probed []headerSyncPeer, headerAddr, primaryAddr string, dedicatedKept bool) []headerSyncPeer {
	var spare []headerSyncPeer
	for _, extra := range probed {
		if extra.conn == nil || extra.addr == "" {
			continue
		}
		if dedicatedKept && extra.addr == headerAddr {
			continue
		}
		if primaryAddr != "" && extra.addr == primaryAddr {
			continue
		}
		spare = append(spare, extra)
	}
	return spare
}

// dialExtraHeaderSyncPeer handshakes one outbound peer excluding excludeAddr (for a block-primary
// session while header sync runs on another connection).
func dialExtraHeaderSyncPeer(ctx context.Context, d net.Dialer, addrs []string, p chain.Params, subVer string, localServices uint64, excludeAddr string, scorer *BlockPeerScorer, book *AddrBook, wantBlockHeight int64) (headerSyncPeer, error) {
	if scorer != nil && wantBlockHeight >= 0 {
		addrs = scorer.DialableOrderForBlock(addrs, excludeAddr, wantBlockHeight)
	}
	for _, addr := range addrs {
		if addr == "" || addr == excludeAddr {
			continue
		}
		if peerAddrBanned(addr) {
			continue
		}
		peer, err := probeDialHandshake(ctx, d, addr, p, subVer, localServices, scorer, book)
		if err != nil {
			if scorer != nil {
				scorer.NoteDialFailure(addr)
			}
			continue
		}
		return peer, nil
	}
	return headerSyncPeer{}, fmt.Errorf("no handshaked peer excluding %q", excludeAddr)
}

// HeaderSyncProbeCandidates orders dial targets for startup:
// 1. Configured addnode peers
// 2. Proven responsive peers (BlockPeerScorer TopPeers)
// 3. Fresh DNS/seed discoveries
// 4. Remaining known addresses
func HeaderSyncProbeCandidates(discovered []string, scorer *BlockPeerScorer, addnode []string) []string {
	seen := make(map[string]struct{})
	var manual []string
	addManual := func(a string) {
		if a == "" || peerAddrBanned(a) {
			return
		}
		if _, ok := seen[a]; ok {
			return
		}
		seen[a] = struct{}{}
		manual = append(manual, a)
	}
	for _, a := range addnode {
		addManual(a)
	}

	var proven []string
	addProven := func(a string) {
		if a == "" || peerAddrBanned(a) {
			return
		}
		if _, ok := seen[a]; ok {
			return
		}
		seen[a] = struct{}{}
		proven = append(proven, a)
	}
	if scorer != nil {
		for _, row := range scorer.TopPeers(48) {
			addProven(row.Addr)
		}
		if len(proven) > 1 {
			proven = scorer.DialableOrder(proven, "")
		}
	}

	var fresh []string
	addFresh := func(a string) {
		if a == "" || peerAddrBanned(a) {
			return
		}
		if _, ok := seen[a]; ok {
			return
		}
		seen[a] = struct{}{}
		fresh = append(fresh, a)
	}
	for i, a := range discovered {
		if i >= headerSyncProbeFreshCap {
			break
		}
		addFresh(a)
	}

	var rest []string
	addRest := func(a string) {
		if a == "" || peerAddrBanned(a) {
			return
		}
		if _, ok := seen[a]; ok {
			return
		}
		seen[a] = struct{}{}
		rest = append(rest, a)
	}
	if scorer != nil {
		for _, a := range scorer.KnownAddresses() {
			addRest(a)
		}
	}
	for i, a := range discovered {
		if i < headerSyncProbeFreshCap {
			continue
		}
		addRest(a)
	}
	if scorer != nil {
		rest = scorer.DialableOrder(rest, "")
	}
	out := make([]string, 0, len(manual)+len(proven)+len(fresh)+len(rest))
	out = append(out, manual...)
	out = append(out, SpreadHostPortsByGroup16(proven)...)
	// /16 spread so parallel header probes hit diverse networks (DNS seeds often cluster).
	out = append(out, SpreadHostPortsByGroup16(fresh)...)
	out = append(out, SpreadHostPortsByGroup16(rest)...)
	return p2p.PreferIPv4First(out)
}

// headerSyncProbeShouldReturn is true once we have enough handshakes for parallel
// header assist (or maxProbe), or the dial list is exhausted. Returning after the
// first peer canceled the rest of the probe pool (live: 1 peer, no assist).
func headerSyncProbeShouldReturn(n, maxProbe int, firstReady time.Time, now time.Time, grace time.Duration, addrsExhausted bool) bool {
	if n <= 0 {
		return addrsExhausted
	}
	if maxProbe > 0 && n >= maxProbe {
		return true
	}
	minReady := headerSyncPeerProbeMinReady
	if minReady < 1 {
		minReady = 1
	}
	if maxProbe > 0 && minReady > maxProbe {
		minReady = maxProbe
	}
	if n < minReady {
		return addrsExhausted
	}
	if !firstReady.IsZero() && (grace <= 0 || !now.Before(firstReady.Add(grace))) {
		return true
	}
	return addrsExhausted
}

// ShouldStartInlineHeaderSyncFromProbe is true when startup already has handshaked
// peers. headerCatchUpPending means getheaders is required, not that live sockets
// should be thrown away while background recovery dials again.
func ShouldStartInlineHeaderSyncFromProbe(probedN int, catchUpPending bool) bool {
	_ = catchUpPending
	return probedN > 0
}

// probeHeaderSyncPeers dials discovery candidates in parallel and returns as soon as the
// first handshake lands (plus a short grace to collect a couple more). Sorted by
// advertised start height descending (Core: prefer peers on the longest chain).
func probeHeaderSyncPeers(ctx context.Context, d net.Dialer, addrs []string, p chain.Params, subVer string, localServices uint64, maxProbe int, scorer *BlockPeerScorer, book *AddrBook) ([]headerSyncPeer, error) {
	if maxProbe < 1 {
		maxProbe = 1
	}
	if maxProbe > headerSyncPeerProbeMax {
		maxProbe = headerSyncPeerProbeMax
	}
	probeDialer := d
	probeDialer.Timeout = 8 * time.Second
	workers := headerSyncPeerProbeConcurrency
	if workers > maxProbe {
		workers = maxProbe
	}
	if workers > maxOutboundDialInFlight {
		workers = maxOutboundDialInFlight
	}
	applog.Line("net", fmt.Sprintf("header sync peer probe: up to %d handshakes, %d parallel workers (max %d dials, %s timeout)",
		maxProbe, workers, headerSyncPeerProbeDials, probeDialer.Timeout))

	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	var out []headerSyncPeer
	var lastDialErr error
	var addrIdx int
	var attempts int
	var firstReady time.Time
	firstCh := make(chan struct{})
	var firstOnce sync.Once

	tryNextAddr := func() (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		if headerSyncProbeShouldReturn(len(out), maxProbe, firstReady, time.Now(), headerSyncPeerProbeFirstGrace, attempts >= headerSyncPeerProbeDials || addrIdx >= len(addrs)) {
			return "", false
		}
		if len(out) >= maxProbe || attempts >= headerSyncPeerProbeDials {
			return "", false
		}
		for addrIdx < len(addrs) {
			a := addrs[addrIdx]
			addrIdx++
			if a == "" {
				continue
			}
			// Banned peers must not consume the 48-dial budget - that left recovery at
			// "48/48, 0 connected" while only dialing dead/banned scored addresses.
			if peerAddrBanned(a) {
				continue
			}
			attempts++
			return a, true
		}
		return "", false
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-probeCtx.Done():
					return
				default:
				}
				mu.Lock()
				done := headerSyncProbeShouldReturn(len(out), maxProbe, firstReady, time.Now(), headerSyncPeerProbeFirstGrace, attempts >= headerSyncPeerProbeDials || addrIdx >= len(addrs))
				mu.Unlock()
				if done {
					return
				}
				addr, ok := tryNextAddr()
				if !ok {
					return
				}
				peer, err := probeDialHandshake(probeCtx, probeDialer, addr, p, subVer, localServices, scorer, book)
				if err != nil {
					mu.Lock()
					lastDialErr = err
					n := int(attempts)
					connected := len(out)
					mu.Unlock()
					msg := fmt.Sprintf("dial %s: %v (probe %d/%d, %d connected)", addr, err, n, headerSyncPeerProbeDials, connected)
					if isBadMagicP2PErr(err) {
						msg += fmt.Sprintf(" - expected P2P magic %x for this network", p.Magic)
					}
					applog.Line("net", msg)
					continue
				}
				mu.Lock()
				if len(out) < maxProbe {
					out = append(out, peer)
					applog.Line("net", fmt.Sprintf("probed %s (peer start height %d)", addr, peer.startHeight()))
					if firstReady.IsZero() {
						firstReady = time.Now()
						firstOnce.Do(func() { close(firstCh) })
					}
					if len(out) >= maxProbe {
						cancel()
					}
				} else {
					closeHeaderSyncPeer(peer)
				}
				mu.Unlock()
			}
		}()
	}
	workersDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(workersDone)
	}()
	select {
	case <-firstCh:
		// Do not cancel on first-peer grace alone: wait until MinReady handshakes
		// (or dials exhaust) so parallel header assist has real peers.
		deadline := time.NewTimer(15 * time.Second)
		ticker := time.NewTicker(100 * time.Millisecond)
		func() {
			defer deadline.Stop()
			defer ticker.Stop()
			for {
				select {
				case <-deadline.C:
					cancel()
					return
				case <-workersDone:
					return
				case <-probeCtx.Done():
					return
				case <-ticker.C:
					mu.Lock()
					n := len(out)
					ready := firstReady
					mu.Unlock()
					if headerSyncProbeShouldReturn(n, maxProbe, ready, time.Now(), headerSyncPeerProbeFirstGrace, false) {
						cancel()
						return
					}
				}
			}
		}()
	case <-workersDone:
	case <-ctx.Done():
		cancel()
	}
	<-workersDone

	mu.Lock()
	nAttempts := attempts
	mu.Unlock()
	if len(out) == 0 {
		if lastDialErr != nil {
			return nil, fmt.Errorf("no peer handshakes succeeded after %d dial attempts (last: %w); set peer=host:port in dogecoinconf.json or check firewall", nAttempts, lastDialErr)
		}
		return nil, fmt.Errorf("no peer handshakes succeeded after %d dial attempts", nAttempts)
	}
	if len(out) < maxProbe {
		applog.Line("net", fmt.Sprintf("header sync peer probe: starting with %d peer(s) after %d dial attempt(s)", len(out), nAttempts))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].startHeight() > out[j].startHeight()
	})
	applog.Line("headers", fmt.Sprintf("header sync peer probe: %d handshaked, best %s (start height %d)",
		len(out), out[0].addr, out[0].startHeight()))
	return out, nil
}

// pickBlockPrimaryPeer chooses the best outbound peer for block getdata among probed sessions.
// Prefers full NODE_NETWORK peers when wantHeight is ancient (Core: pruned peers cannot serve genesis).
func pickBlockPrimaryPeer(probed []headerSyncPeer, excludeHeaderAddr string, wantHeight int64) (headerSyncPeer, bool) {
	bestScore := -1 << 30
	var best headerSyncPeer
	found := false
	for _, p := range probed {
		if p.addr == "" || p.addr == excludeHeaderAddr || p.dv == nil {
			continue
		}
		if peerAddrBanned(p.addr) {
			continue
		}
		score := int(p.startHeight())
		if chain.PeerLikelyHasBlock(p.dv.Services, p.dv.StartHeight, wantHeight) {
			if chain.HasFullBlockRelay(p.dv.Services) && p.dv.Services&chain.ServiceNetworkLimited == 0 {
				score += 1_000_000_000
			} else {
				score += 100_000_000
			}
		} else {
			score -= 500_000_000
		}
		if score > bestScore {
			bestScore = score
			best = p
			found = true
		}
	}
	return best, found
}

func probeDialHandshake(ctx context.Context, d net.Dialer, addr string, p chain.Params, subVer string, localServices uint64, scorer *BlockPeerScorer, book *AddrBook) (headerSyncPeer, error) {
	if peerAddrBanned(addr) {
		return headerSyncPeer{}, fmt.Errorf("peer is banned")
	}
	RecordOutboundDialTry(book, addr)
	c, _, err := DialP2POutbound(ctx, d, addr)
	if err != nil {
		RecordOutboundHandshakeResult(book, addr, err)
		if scorer != nil {
			scorer.NoteDialFailure(addr)
		}
		return headerSyncPeer{}, err
	}
	ctr := newNetByteCounter()
	wrapped := &countingConn{Conn: c, ctr: ctr}
	hsCtx, hsCancel := context.WithTimeout(ctx, outboundDialTimeout)
	dv, err := Handshake(hsCtx, wrapped, p, subVer, localServices)
	hsCancel()
	if err != nil {
		_ = wrapped.Close()
		RecordOutboundHandshakeResult(book, addr, err)
		if scorer != nil {
			scorer.NoteDialFailure(addr)
		}
		return headerSyncPeer{}, err
	}
	if reason := unusableSyncPeer(dv, p, -1); reason != "" {
		_ = wrapped.Close()
		RecordOutboundHandshakeResult(book, addr, fmt.Errorf("%s", reason))
		if scorer != nil {
			scorer.NoteDialFailure(addr)
		}
		return headerSyncPeer{}, fmt.Errorf("incompatible peer (%s)", reason)
	}
	RecordOutboundPeerHandshake(book, scorer, addr, dv, nil)
	return headerSyncPeer{
		addr: addr,
		conn: wrapped,
		mw:   NewMsgWriter(wrapped, p.Magic),
		ctr:  ctr,
		dv:   dv,
	}, nil
}
