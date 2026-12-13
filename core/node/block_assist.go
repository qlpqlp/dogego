// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/p2p"
)

// blockAssistIdleSleep is how long the assist loop waits when the coordinator reports catch-up.
const blockAssistIdleSleep = 750 * time.Millisecond

// blockAssistWindowFullSleep is a short wait when this lane has no claim but other lanes
// still have getdata in flight (Core keeps asking as soon as a slot opens).
const blockAssistWindowFullSleep = 100 * time.Millisecond

// blockAssistDrainTimeout bounds draining unsolicited P2P messages between getdata batches.
const blockAssistDrainTimeout = 100 * time.Millisecond

// blockAssistPreFetchDrain retained for docs; assist sessions use a 50ms drain instead.
const blockAssistPreFetchDrain = 50 * time.Millisecond

// blockAssistSessionIdleRotate disconnects assist peers that never deliver blocks (claimBatch spin).
const blockAssistSessionIdleRotate = 60 * time.Second

// blockAssistNoPeerLogInterval rate-limits "no peer" lines when dial candidates are exhausted.
const blockAssistNoPeerLogInterval = 30 * time.Second

// Assist dials must not share the 15s relay Dialer timeout or 5-minute addrbook LastTry
// cooldown: 24 workers walking the pool sequentially poison every learned address.
const (
	blockAssistDialTimeout     = 4 * time.Second
	blockAssistMaxDialAttempts = 2
	blockAssistRetrySleep      = time.Second
)

// StartBlockAssist launches background goroutines that download missing raw blocks over
// dedicated outbound peers so the main session stays responsive for inv/headers/tx.
// syncWorkerCount is total parallel lanes (assist + primary); assist lane id = workerID+1.
// primaryExcl is read on each dial attempt so assist peers track primary auto-redial.
func StartBlockAssist(ctx context.Context, d net.Dialer, candidates *BlockAssistCandidates, primaryExcl *PrimaryExclude, p chain.Params, userAgent string, localServices uint64, bs *BlockStoreCtx, raw *progressiveRawState, workers int, syncWorkerCount int, scorer *BlockPeerScorer, assistReg *AssistPeerRegistry, book *AddrBook) {
	if bs == nil || raw == nil || candidates == nil || candidates.Len() == 0 {
		return
	}
	if workers < 1 {
		workers = minBlockAssistWorkers
	}
	if scorer == nil {
		scorer = NewBlockPeerScorer()
	}
	for w := 0; w < workers; w++ {
		workerID := w
		laneID := workerID + 1
		if syncWorkerCount < laneID+1 {
			syncWorkerCount = laneID + 1
		}
		go runBlockAssistWorker(ctx, d, candidates, primaryExcl, workerID, workers, p, userAgent, localServices, bs, raw, laneID, syncWorkerCount, scorer, assistReg, book)
	}
}

func runBlockAssistWorker(ctx context.Context, d net.Dialer, pool *BlockAssistCandidates, primaryExcl *PrimaryExclude, workerID, nWorkers int, p chain.Params, userAgent string, localServices uint64, bs *BlockStoreCtx, raw *progressiveRawState, laneID, syncWorkerCount int, scorer *BlockPeerScorer, assistReg *AssistPeerRegistry, book *AddrBook) {
	var lastNoPeerLog time.Time
	var stickyAddr string // last peer that delivered blocks; redial first while still hot
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if !raw.bodiesDownloadActive(bs) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(blockAssistIdleSleep):
			}
			continue
		}
		exclude := ""
		if primaryExcl != nil {
			exclude = primaryExcl.Addr()
		}
		candidates := scorer.CandidatesForWorker(pool.Snapshot(), exclude, workerID, nWorkers, blockFetchWantHeight(bs))
		if assistReg != nil {
			candidates = preferUnusedAssistPeers(candidates, assistReg.InUseAddrs())
		}
		// Sticky productive peer stays first when free - PreferUnused already demoted in-use hosts.
		if stickyAddr != "" && stickyAddr != exclude && !assistAddrInCooldown(scorer, stickyAddr) {
			inUse := false
			if assistReg != nil {
				for _, a := range assistReg.InUseAddrs() {
					if a == stickyAddr {
						inUse = true
						break
					}
				}
			}
			if !inUse {
				candidates = prependUniqueAddr(candidates, stickyAddr)
			}
		}
		if len(candidates) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(blockAssistRetrySleep):
			}
			continue
		}
		var lastErr error
		connected := false
		skippedCooldown := 0
		dialAttempts := 0
		for _, addr := range candidates {
			// DialableOrder still appends cooling peers as a last-resort fallback.
			// Assist must not hammer them: bad-magic / reject peers were reconnecting
			// within ~500ms on the same lane (log: disconnect → immediate reconnect).
			if assistAddrInCooldown(scorer, addr) {
				skippedCooldown++
				continue
			}
			if assistReg != nil && assistReg.Has(addr) {
				continue
			}
			if IsSelfAddr(addr) {
				continue
			}
			if dialAttempts >= blockAssistMaxDialAttempts {
				break
			}
			dialAttempts++
			if !acquireOutboundDial(ctx) {
				lastErr = ctx.Err()
				break
			}
			dialCtx, cancel := context.WithTimeout(ctx, blockAssistDialTimeout)
			c, err := d.DialContext(dialCtx, "tcp", addr)
			cancel()
			releaseOutboundDial()
			if err != nil {
				lastErr = err
				if p2p.ObserveDialError(addr, err) {
					applog.Line("net", "IPv6 dials disabled (network unreachable); preferring IPv4 peers")
				}
				scorer.NoteDialFailure(addr)
				if addr == stickyAddr {
					stickyAddr = ""
				}
				continue
			}
			tuneTCPConnForBlockDownload(c)
			wrapped := net.Conn(c)
			if assistReg != nil {
				ctr := assistReg.Register(addr, laneID)
				if ctr == nil {
					_ = c.Close()
					continue
				}
				wrapped = &countingConn{Conn: c, ctr: ctr}
			}
			hsCtx, hsCancel := context.WithTimeout(ctx, blockAssistDialTimeout)
			dv, err := HandshakeDownloadOnly(hsCtx, wrapped, p, userAgent)
			hsCancel()
			if err != nil {
				_ = c.Close()
				if assistReg != nil {
					assistReg.Unregister(addr)
				}
				lastErr = err
				scorer.NoteDialFailure(addr)
				if addr == stickyAddr {
					stickyAddr = ""
				}
				continue
			}
			RecordOutboundPeerHandshake(book, scorer, addr, dv, nil)
			wantH := blockFetchWantHeight(bs)
			if reason := unusableSyncPeer(dv, p, wantH); reason != "" {
				_ = c.Close()
				if assistReg != nil {
					assistReg.Unregister(addr)
				}
				applog.Line("block", fmt.Sprintf("block-assist skip %s (%s)", addr, reason))
				continue
			}
			if wantH >= 0 && !chain.PeerLikelyHasBlock(dv.Services, dv.StartHeight, wantH) {
				_ = c.Close()
				if assistReg != nil {
					assistReg.Unregister(addr)
				}
				applog.Line("block", fmt.Sprintf("block-assist skip %s (BIP159 limited; cannot serve height %d)", addr, wantH))
				continue
			}
			applog.Line("block", fmt.Sprintf("block-assist worker %d connected to %s (lane %d/%d)", laneID-1, addr, laneID, syncWorkerCount))
			connected = true
			sessionBlocks := runBlockAssistSession(ctx, wrapped, addr, p, bs, raw, laneID, scorer, book)
			if sessionBlocks > 0 {
				stickyAddr = addr
			} else if addr == stickyAddr {
				// Idle/failed session - allow rotation next loop.
				stickyAddr = ""
			}
			if assistReg != nil {
				assistReg.Unregister(addr)
			}
			_ = c.Close()
			break
		}
		if !connected {
			if lastErr != nil && time.Since(lastNoPeerLog) >= blockAssistNoPeerLogInterval {
				lastNoPeerLog = time.Now()
				applog.Line("block", fmt.Sprintf("block-assist worker %d: no peer: %v", laneID-1, lastErr))
			} else if lastErr == nil && skippedCooldown > 0 && time.Since(lastNoPeerLog) >= blockAssistNoPeerLogInterval {
				lastNoPeerLog = time.Now()
				applog.Line("block", fmt.Sprintf("block-assist worker %d: %d candidate(s) in cooldown; waiting", laneID-1, skippedCooldown))
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(blockAssistRetrySleep):
			}
		}
	}
}

func prependUniqueAddr(addrs []string, first string) []string {
	if first == "" {
		return addrs
	}
	out := make([]string, 0, len(addrs)+1)
	out = append(out, first)
	for _, a := range addrs {
		if a == "" || a == first {
			continue
		}
		out = append(out, a)
	}
	return out
}

// assistAddrInCooldown is true when the address must not be dialed for block assist:
// BanManager download ban, wrong P2P port (e.g. Bitcoin :8333), or block-peer scorer cooldown.
func assistAddrInCooldown(scorer *BlockPeerScorer, addr string) bool {
	if addr == "" {
		return false
	}
	if peerAddrBanned(addr) {
		return true
	}
	if assistAddrWrongP2PPort(addr) {
		return true
	}
	if scorer == nil {
		return false
	}
	st, ok := scorer.Stats(addr)
	return ok && st.InCooldown
}

// assistAddrWrongP2PPort rejects well-known non-Dogecoin listen ports that leak into addr gossip.
func assistAddrWrongP2PPort(addr string) bool {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil || portStr == "" {
		return false
	}
	port, err := net.LookupPort("tcp", portStr)
	if err != nil || port <= 0 {
		return false
	}
	switch port {
	case 22556, 44556, 18444: // mainnet / testnet / regtest Dogecoin defaults
		return false
	case 8333, 18333, 38333, 18445: // Bitcoin family ports
		return true
	default:
		// Allow alternate Dogecoin ports peers advertise; only hard-reject BTC defaults above.
		return false
	}
}

func runBlockAssistSession(ctx context.Context, conn net.Conn, addr string, p chain.Params, bs *BlockStoreCtx, raw *progressiveRawState, laneID int, scorer *BlockPeerScorer, book *AddrBook) int {
	w := NewMsgWriter(conn, p.Magic)
	w.PeerAddr = addr
	var ping peerPingTracker
	sessionBlocks := 0
	sessionStart := time.Now()
	lastBodyAt := sessionStart
	defer func() {
		if raw != nil {
			raw.ReleaseLaneInFlight(laneID)
		}
		if sessionBlocks > 0 {
			scorer.NoteBlocksDelivered(addr, sessionBlocks)
		}
	}()
	// Drain post-handshake chatter only briefly (MemeBlocks starts getdata immediately).
	drainAssistInboundFor(conn, p.Magic, w, &ping, 50*time.Millisecond, bs)
	for {
		select {
		case <-ctx.Done():
			return sessionBlocks
		default:
		}
		if !raw.bodiesDownloadActive(bs) {
			return sessionBlocks
		}
		// Ask for the next missing bodies, then read one message. A blocking
		// getdata read held this socket until the batch timed out and dropped
		// any headers the peer sent in the meantime.
		if raw != nil && bs != nil && BodiesBehindHeaders(bs) {
			raw.askBodiesNow(bs, nil, w, laneID, -1)
		}
		_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
		cmd, pl, err := w.ReadMessage()
		n := 0
		if err == nil {
			switch cmd {
			case "ping":
				err = replyPing(w, pl)
			case "pong":
				ping.notePong(pl)
			case "block":
				if raw != nil && raw.acceptClaimedBlock(w, p, bs, pl) {
					n = 1
				} else if bs != nil {
					HandleBroadcastBlock(w, bs, addr, nil, pl)
				}
			case "headers":
				if bs != nil && bs.Journal != nil {
					cnt, _, herr := ApplyHeadersMessage(bs.Journal, bs.Aux, p, pl, bs.NetworkTimeUnix(), bs)
					if herr != nil {
						applog.Line("headers", "block-assist "+addr+" headers: "+herr.Error())
					} else if cnt > 0 && raw != nil {
						if tip, terr := bs.Journal.TipHeight(); terr == nil {
							raw.OnTipChanged(tip)
						}
						raw.askBodiesNow(bs, nil, w, laneID, -1)
					}
				}
			case "notfound":
				if raw != nil {
					raw.releaseNotFoundBlocks(pl)
				}
			}
			if err != nil {
				if IsBenignShutdownErr(err) {
					return sessionBlocks
				}
				applog.Line("block", "block-assist "+addr+": "+err.Error())
				return sessionBlocks
			}
			if n > 0 {
				sessionBlocks += n
				lastBodyAt = time.Now()
				if scorer != nil {
					scorer.NoteBlocksDelivered(addr, n)
				}
			}
			continue
		}
		if isNetTimeout(err) {
			err = nil
			n = 0
		}
		if err != nil {
			if IsBenignShutdownErr(err) {
				return sessionBlocks
			}
			if errors.Is(err, ErrBlockDownloadStall) || errors.Is(err, ErrBlockDownloadTimeout) {
				applog.Line("block", "block-assist disconnect: "+err.Error())
				return sessionBlocks
			}
			if shouldRotatePeerForStubBlock(err) {
				penalizeStubBlockPeer(scorer, book, addr)
				applog.Line("block", fmt.Sprintf("block-assist %s sent undersized block stub - disconnecting", addr))
				return sessionBlocks
			}
			hard := sessionFailureHardFromFetchErr(err) || shouldRotatePeerForForwardIBDFetch(err, blockFetchWantHeight(bs))
			if strings.Contains(err.Error(), "bad magic") {
				penalizeWrongNetworkPeer(scorer, book, addr, err)
			} else {
				penalizeBlockPeer(scorer, book, addr, hard)
			}
			if shouldRedialPrimaryForAncientFetch(err, blockFetchWantHeight(bs)) || shouldRotatePeerForForwardIBDFetch(err, blockFetchWantHeight(bs)) {
				applog.Line("block", fmt.Sprintf("block-assist %s cannot serve blocks (%v) - disconnecting", addr, err))
				return sessionBlocks
			}
			applog.Line("block", "block-assist fetch: "+err.Error())
			return sessionBlocks
		}
		if n > 0 {
			sessionBlocks += n
			lastBodyAt = time.Now()
			if scorer != nil {
				scorer.NoteBlocksDelivered(addr, n)
			}
		}
		drainAssistInboundFor(conn, p.Magic, w, &ping, 20*time.Millisecond, bs)
		ping.maybePing(w)
		if n == 0 && !raw.bodiesDownloadActive(bs) {
			return sessionBlocks
		}
		if n == 0 {
			laneBusy := raw != nil && raw.laneHasActiveBatch(laneID)
			laneOwnsHeights := raw != nil && raw.laneHasInFlight(laneID)
			// Hole free + this lane idle: retry getdata immediately instead of parking on
			// HoleReclaimWaitCh (that left live IBD at ~0 blk/min between notfound rotations).
			if !laneBusy && !laneOwnsHeights && bs != nil && BodiesBehindHeaders(bs) {
				// Always ask. requestBodiesOnPeer drops an abandoned hole claim
				// and writes getdata. Skipping when heightInFlight was set left
				// the mark in place after the read loop had already returned.
				if raw != nil && w != nil {
					raw.requestBodiesOnPeer(w, p, bs, laneID)
				}
				if time.Since(lastBodyAt) < blockAssistSessionIdleRotate {
					select {
					case <-ctx.Done():
						return sessionBlocks
					case <-time.After(50 * time.Millisecond):
					}
					continue
				}
			}
			// Owning in-flight heights used to spin on a 100ms wait forever. The
			// read loop that owned the batch had already returned, so the hole
			// stayed claimed and no peer was rotated (live: assist connected,
			// then no further block-assist log while contiguous sat still).
			stuck := time.Since(lastBodyAt) >= blockAssistSessionIdleRotate && time.Since(sessionStart) >= 10*time.Second
			if stuck && (laneOwnsHeights || laneBusy) {
				if raw != nil && raw.cancelLaneActiveBatch(laneID) {
					applog.Line("block", fmt.Sprintf("block-assist %s cancel hung getdata batch; rotating peer", addr))
				}
				return sessionBlocks
			}
			// Dual-queue: global ahead in-flight on OTHER lanes must not reset this assist's
			// idle clock forever (that blocked peer rotation while hole stayed stuck).
			if laneOwnsHeights || (laneBusy && time.Since(lastBodyAt) < blockAssistSessionIdleRotate) {
				// Do not reset lastBodyAt merely because heights are claimed - a stuck hole
				// owner must still idle-rotate after blockAssistSessionIdleRotate.
				wake := raw.HoleReclaimWaitCh()
				select {
				case <-ctx.Done():
					return sessionBlocks
				case <-wake:
				case <-time.After(blockAssistWindowFullSleep):
				}
				continue
			}
			if laneBusy {
				if time.Since(lastBodyAt) >= blockAssistSessionIdleRotate && time.Since(sessionStart) >= 10*time.Second {
					if raw.cancelLaneActiveBatch(laneID) {
						applog.Line("block", fmt.Sprintf("block-assist %s cancel hung getdata batch (zero in-flight); rotating peer", addr))
					}
					return sessionBlocks
				}
				wake := raw.HoleReclaimWaitCh()
				select {
				case <-ctx.Done():
					return sessionBlocks
				case <-wake:
				case <-time.After(blockAssistWindowFullSleep):
				}
				continue
			}
			if time.Since(lastBodyAt) >= blockAssistSessionIdleRotate && time.Since(sessionStart) >= 10*time.Second {
				applog.Line("block", fmt.Sprintf("block-assist %s idle without blocks for %s; rotating peer", addr, blockAssistSessionIdleRotate))
				return sessionBlocks
			}
			wake := raw.HoleReclaimWaitCh()
			select {
			case <-ctx.Done():
				return sessionBlocks
			case <-wake:
			case <-time.After(blockAssistIdleSleep):
			}
		}
	}
}

func drainAssistInbound(conn net.Conn, magic [4]byte, w *MsgWriter, ping *peerPingTracker, bs *BlockStoreCtx) {
	drainAssistInboundFor(conn, magic, w, ping, blockAssistDrainTimeout, bs)
}

func drainAssistInboundFor(conn net.Conn, magic [4]byte, w *MsgWriter, ping *peerPingTracker, window time.Duration, bs *BlockStoreCtx) {
	deadline := time.Now().Add(window)
	for {
		if time.Now().After(deadline) {
			return
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(remain))
		cmd, pl, err := w.ReadMessage()
		if err != nil {
			return
		}
		switch cmd {
		case "ping":
			_ = replyPing(w, pl)
		case "pong":
			if ping != nil {
				ping.notePong(pl)
			}
		case "sendcmpct":
			_, _ = NoteSendCmpctEphemeral(pl)
		case "block":
			if _, ok := storeInboundBlockBody(bs, pl, -1); ok {
				continue
			}
		default:
			// inv, headers, tx, etc. - ignored on block-assist link
		}
	}
}

// StartBlockAssistWorkers is EnsureBlockAssistWorkers (kept for call sites).
func StartBlockAssistWorkers(ctx context.Context, d net.Dialer, candidates *BlockAssistCandidates, primaryExcl *PrimaryExclude, p chain.Params, userAgent string, localServices uint64, bs *BlockStoreCtx, raw *progressiveRawState, workers int, scorer *BlockPeerScorer, assistReg *AssistPeerRegistry, book *AddrBook) {
	EnsureBlockAssistWorkers(BlockAssistLaunchParams{
		Ctx: ctx, Dialer: d, Candidates: candidates, PrimaryExcl: primaryExcl, Params: p,
		UserAgent: userAgent, LocalServices: localServices, BlockStore: bs, Raw: raw,
		Workers: workers, Scorer: scorer, AssistReg: assistReg, AddrBook: book,
	})
}

// preferUnusedAssistPeers moves in-use assist peers to the end so parallel lanes avoid hammering one host (Core: one block sync per peer).
func preferUnusedAssistPeers(candidates []string, inUse []string) []string {
	if len(candidates) <= 1 || len(inUse) == 0 {
		return candidates
	}
	busy := make(map[string]struct{}, len(inUse))
	for _, a := range inUse {
		if a != "" {
			busy[a] = struct{}{}
		}
	}
	var fresh, used []string
	for _, a := range candidates {
		if _, ok := busy[a]; ok {
			used = append(used, a)
		} else {
			fresh = append(fresh, a)
		}
	}
	if len(fresh) == 0 {
		return candidates
	}
	return append(fresh, used...)
}

// assistPeerCandidates returns dial targets for the block-assist goroutine (DNS/fixed seeds + ranked history).
func assistPeerCandidates(ctx context.Context, p chain.Params, discovered []string, scorer *BlockPeerScorer, wantBlockHeight int64) []string {
	var base []string
	if len(discovered) > 0 {
		base = discovered
	} else {
		// Never block body IBD on DNS; fixed seeds are enough to start getdata (Core).
		base = p2p.ImmediateSeedAddresses(p)
	}
	base = SpreadHostPortsByGroup16(base)
	if scorer != nil {
		return p2p.PreferIPv4First(scorer.MergeDiscoveryCandidates(base, wantBlockHeight))
	}
	return p2p.PreferIPv4First(base)
}
