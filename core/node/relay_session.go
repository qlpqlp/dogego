// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/clock"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/pow"
	"dogego/rpc"
	"dogego/store"
	"dogego/wire"
)

// RelayEnv holds node services shared by relay peer read loops.
type RelayEnv struct {
	Network                chain.Network
	FullNode               bool
	AllowUnverifiedMempool bool
	FullRBF                bool
	Standard               consensus.StandardPolicy
	MempoolLimits          consensus.MempoolRelayLimits

	Journal       *store.HeaderJournal
	Aux           *store.HeaderAuxJournal
	ChainPolicy   *store.ChainPolicy
	BlockStore    *BlockStoreCtx
	Pool          *mempool.Pool
	Orphans       *mempool.OrphanPool
	TxIndex       *store.TxIndex
	RawBlocks     *store.RawBlockStore
	BlockFilters  *store.BlockFilterIndex
	PeerFeeFilter *FeeFilterSet
	TipWait       *rpc.TipWaiter
	RawFill       *progressiveRawState
	Misbehavior   *MisbehaviorTracker
	DGRFanIn      func(cmd string, payload []byte)
}

func runRelayPeerSession(ctx context.Context, env RelayEnv, pm *PeerMgr, link *peerLink) {
	defer func() {
		if env.RawFill != nil && link != nil {
			if lane := env.RawFill.peekLaneForAddr(link.addr); lane > 0 {
				env.RawFill.ReleaseLaneInFlight(lane)
			}
		}
		pm.removeSession(link.addr)
	}()
	defer func() {
		recoverPeerPanicValue(recover(), "relay session", link.addr, env.Misbehavior, func() {
			if link.conn != nil {
				_ = link.conn.Close()
			}
		})
	}()
	p := pm.params
	mw := link.mw
	lastRecv := time.Time{}
	servedUs := false
	// blockBurst keeps reading queued block frames before the next getdata.
	// Asking again on every message filled the send buffer; the 5s write
	// deadline then stalled the read and the peer delivered ~0.2 blk/s.
	blockBurst := 0
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		relayBodyFetch := env.FullNode && env.RawFill != nil && env.BlockStore != nil && env.RawFill.bodiesDownloadActive(env.BlockStore)
		readTO := LivePeerReadIdle(relayBodyFetch)
		if link.ping.pingTimedOutUnanswered(lastRecv) {
			applog.Line("net", "relay peer "+link.addr+" ping timed out")
			_ = pm.DisconnectPeer(link.addr)
			return
		}
		if err := link.ping.maybePing(mw); err != nil {
			applog.Line("net", fmt.Sprintf("relay peer %s ping write: %v", link.addr, err))
			_ = pm.DisconnectPeer(link.addr)
			return
		}
		// MemeBlocks maybeFetch: every connected peer keeps getdata unless assist
		// sessions are already saturating the window. Deferring while assist=0 left
		// inflight empty (live: 6 outbound relays idle, 0 assist connections).
		// Assist sessions that are up but not holding contiguous+1 must not block
		// relay getdata. Live: 23 assist links, hole free, relays never asked.
		holeBusy := false
		if env.BlockStore != nil && env.RawFill != nil {
			cont := env.BlockStore.ContiguousRawHeight()
			hole := cont + 1
			if cont < 0 {
				hole = 0
			}
			holeBusy = env.RawFill.heightInFlight(hole)
		}
		deferRelayBody := relayBodyFetch && holeBusy && shouldDeferRelayBodyFetch(env.BlockStore, liveAssistSessionCount())
		if blockBurst == 0 {
			maybeRelayHeaderCatchUp(env, link, p)
		}
		peerTooShort := relayPeerTooShortForBlocks(link, env.BlockStore)
		if blockBurst == 0 && relayBodyFetch {
			if nearTipBodies(env.BlockStore) {
				env.RawFill.raceNextBodies(env.BlockStore, pm, mw)
			} else if !deferRelayBody && !peerTooShort {
				if lane := env.RawFill.laneForAddr(link.addr); lane > 0 {
					env.RawFill.fetchMissingHeaderBlocksOnPeer(env.BlockStore, mw, lane, relayPeerKnownHeight(link))
				}
			}
		}
		if blockBurst > 0 {
			readTO = 20 * time.Millisecond
		}
		_ = mw.Conn().SetReadDeadline(time.Now().Add(readTO))
		cmd, pl, err := mw.ReadMessage()
		if err != nil {
			// A read deadline is a poll tick, not a dead peer. Once body IBD
			// finished, relayBodyFetch became false and every quiet relay was
			// disconnected after LivePeerReadIdle (3s). That discarded the
			// long-lived sendheaders/inv subscriptions needed to learn the next
			// mined block immediately.
			if keepRelaySessionAfterReadError(err) {
				blockBurst = 0
				continue
			}
			if relaySessionDroppedEarly(link.since, servedUs, err, time.Now()) {
				cd := time.Duration(0)
				if pm.blockScorer != nil {
					cd = pm.blockScorer.NoteEarlyDisconnect(link.addr)
				}
				applog.Line("net", fmt.Sprintf("relay peer %s closed %s after connect without serving anything (%v); backing off %s", link.addr, time.Since(link.since).Round(time.Millisecond), err, cd.Round(time.Second)))
				return
			}
			applog.Line("net", fmt.Sprintf("relay peer %s closed: %v", link.addr, err))
			if pm.blockScorer != nil {
				pm.blockScorer.NoteSessionFailure(link.addr, false)
			}
			return
		}
		pm.NotePeerRecv(link.addr)
		lastRecv = time.Now()
		pm.NotePeerMsg(link.addr, cmd, len(pl))
		if relayMsgCountsAsService(cmd) {
			servedUs = true
		}
		handleRelayP2PMessage(ctx, env, pm, link, p, mw, cmd, pl)
		if cmd == "block" && relayBodyFetch && blockBurst < 256 {
			blockBurst++
			continue
		}
		blockBurst = 0
	}
}

// relayMsgCountsAsService marks inbound traffic that shows the peer is actually
// relaying chain data to us (not just handshake chatter or its own requests).
func relayMsgCountsAsService(cmd string) bool {
	switch cmd {
	case "headers", "block", "inv", "tx", "cmpctblock", "blocktxn", "notfound":
		return true
	}
	return false
}

// relaySessionDroppedEarly is true when the remote closed a fresh link before
// serving anything. Such peers (Core policy disconnects, full slot tables) must
// not be redialed on the soft 25s cooldown; see BlockPeerScorer.NoteEarlyDisconnect.
func relaySessionDroppedEarly(since time.Time, servedUs bool, err error, now time.Time) bool {
	if servedUs || err == nil || since.IsZero() {
		return false
	}
	if isNetTimeout(err) {
		return false
	}
	return now.Sub(since) < relayEarlyDropWindow
}

func keepRelaySessionAfterReadError(err error) bool {
	return isNetTimeout(err)
}

func handleRelayP2PMessage(ctx context.Context, env RelayEnv, pm *PeerMgr, link *peerLink, p chain.Params, mw *MsgWriter, cmd string, pl []byte) {
	switch cmd {
	case "ping":
		_ = replyPing(mw, pl)
	case "pong":
		link.ping.notePong(pl)
	case "getaddr":
		addrs := pm.AddrSampleForGetAddr(25)
		if len(addrs) == 0 {
			return
		}
		body, err := wire.EncodeAddrPayload(addrs)
		if err != nil {
			return
		}
		_ = mw.Write("addr", body)
	case "addr":
		nets, err := wire.DecodeAddrPayload(pl)
		if err != nil {
			return
		}
		pm.NoteAddrsFromPeer(link.addr, nets)
	case "feefilter":
		fee, err := wire.DecodeFeeFilterPayload(pl)
		if err == nil {
			pm.NotePeerFeeFilter(link.addr, fee)
		}
	case "sendcmpct":
		if announce, _, err := NegotiateSendCmpct(pm, link, mw, pl, nil); err != nil {
			applog.Line("net", fmt.Sprintf("relay %s sendcmpct: %v", link.addr, err))
		} else if announce {
			link.cmpctHBFrom = true
		}
	case "sendheaders":
		// Peer preference only. Echoing it looped forever between two DogeGo nodes.
	case "getcfilters":
		if err := HandleInboundGetCFilters(mw, env.Journal, env.RawBlocks, env.TxIndex, env.BlockFilters, pl); err != nil {
			applog.Line("net", fmt.Sprintf("relay %s getcfilters: %v", link.addr, err))
		}
	case "getcfheaders":
		if err := HandleInboundGetCFHeaders(mw, env.Journal, env.RawBlocks, env.TxIndex, env.BlockFilters, pl); err != nil {
			applog.Line("net", fmt.Sprintf("relay %s getcfheaders: %v", link.addr, err))
		}
	case "getcfcheckpt":
		if err := HandleInboundGetCFCheckpt(mw, env.Journal, env.RawBlocks, env.TxIndex, env.BlockFilters, pl); err != nil {
			applog.Line("net", fmt.Sprintf("relay %s getcfcheckpt: %v", link.addr, err))
		}
	case "cmpctblock":
		cmpctEnv := CmpctServeEnv{Raw: env.RawBlocks, Pool: env.Pool, Block: env.BlockStore}
		HandleInboundCmpctBlock(mw, cmpctEnv, link, pl)
	case "getblocktxn":
		if err := HandleInboundGetBlockTxn(mw, env.RawBlocks, pl); err != nil {
			applog.Line("net", fmt.Sprintf("relay %s getblocktxn: %v", link.addr, err))
		}
	case "blocktxn":
		cmpctEnv := CmpctServeEnv{Raw: env.RawBlocks, Pool: env.Pool, Block: env.BlockStore}
		HandleInboundBlockTxn(mw, cmpctEnv, link, pl)
	case "tx":
		if env.AllowUnverifiedMempool {
			if env.Pool != nil {
				_ = env.Pool.Add(pl)
			}
			break
		}
		if env.Pool == nil {
			break
		}
		if ShouldDropUnsolicitedTxDuringIBD(env.BlockStore) {
			break
		}
		feeHint := uint64(0)
		if env.PeerFeeFilter != nil {
			feeHint = env.PeerFeeFilter.Max()
		}
		var utxo consensus.UtxoOutpointSource
		if env.BlockStore != nil {
			utxo = env.BlockStore.Utxo
		}
		if err := AdmitInboundTx(pl, link.addr, mw, env.Misbehavior, env.Pool, env.Orphans, utxo, env.TxIndex, env.RawBlocks, env.Journal, env.Network, feeHint, env.FullRBF, env.Standard, env.MempoolLimits); err == nil {
			pm.NotePeerTx(link.addr)
			pm.BroadcastTx(pl, link.addr, env.Pool, utxo, env.TxIndex, env.RawBlocks)
			fanInDGR(env, "tx", pl)
		} else if !errors.Is(err, ErrWitnessTxRejected) && !errors.Is(err, consensus.ErrOrphanTx) {
			HandleInboundTxAdmissionFailure(pl, link.addr, mw, env.Misbehavior, err)
		}
	case "getdata":
		serve := GetDataServeEnv{Raw: env.RawBlocks, Pool: env.Pool, TxIx: env.TxIndex, Bloom: pm.PeerBloom(link.addr)}
		serve.OnTxServed = func(txid string) { pm.NoteLocalTxServed(txid) }
		if serve.Raw != nil || serve.Pool != nil || serve.TxIx != nil {
			_ = HandleInboundGetData(ctx, mw, serve, pl)
		}
	case "filterload":
		if err := HandleFilterLoad(pm, link.addr, pl, env.Misbehavior); err != nil {
			applog.Line("net", fmt.Sprintf("relay %s filterload: %v", link.addr, err))
		}
	case "filteradd":
		if err := HandleFilterAdd(pm, link.addr, pl, env.Misbehavior); err != nil {
			applog.Line("net", fmt.Sprintf("relay %s filteradd: %v", link.addr, err))
		}
	case "filterclear":
		HandleFilterClear(pm, link.addr)
	case "getheaders":
		if env.Journal != nil {
			_ = HandleInboundGetHeaders(ctx, mw, GetHeadersServeEnv{Journal: env.Journal, Aux: env.Aux, BlockStore: env.BlockStore}, pl)
		}
	case "notfound":
		if env.RawFill != nil {
			env.RawFill.releaseNotFoundBlocks(pl)
			if env.BlockStore != nil && nearTipBodies(env.BlockStore) {
				env.RawFill.raceNextBodies(env.BlockStore, pm, mw)
			} else if env.BlockStore != nil && BodiesBehindHeaders(env.BlockStore) && !relayPeerTooShortForBlocks(link, env.BlockStore) {
				lane := env.RawFill.laneForAddr(link.addr)
				env.RawFill.fetchMissingHeaderBlocksOnPeer(env.BlockStore, mw, lane, relayPeerKnownHeight(link))
			}
		}
	case "inv":
		followInvTip(pm, mw, env.Journal, p, env.BlockStore, env.RawFill, pl)
		if env.BlockStore != nil {
			HandleInvBlockFetch(ctx, mw, p, env.BlockStore, pl)
		}
		if !env.AllowUnverifiedMempool && env.Pool != nil && !ShouldSuppressInvTxFetchDuringIBD(env.BlockStore) {
			feeHint := uint64(0)
			HandleInvTxFetch(ctx, mw, p, env.Pool, env.Orphans, env.TxIndex, env.RawBlocks, env.Journal,
				feeHint, TxInvMempoolCtx{
					Network: env.Network, AllowUnverifiedMempool: env.AllowUnverifiedMempool,
					FullRBF: env.FullRBF, Standard: env.Standard, MempoolLimits: env.MempoolLimits,
				}, link.addr, env.Misbehavior, pm, pl)
		}
		fanInDGR(env, "inv", pl)
	case "block":
		if env.BlockStore != nil && env.RawFill != nil && env.RawFill.acceptBelowCoverageBlock(mw, p, env.BlockStore, pl) {
			if pm.blockScorer != nil {
				pm.blockScorer.NoteBlocksDelivered(link.addr, 1)
			}
			break
		}
		if env.BlockStore != nil {
			HandleBroadcastBlock(mw, env.BlockStore, link.addr, env.Misbehavior, pl)
			RelayStoredBlock(env.BlockStore, pl, link.addr)
			if pm.blockScorer != nil {
				pm.blockScorer.NoteBlocksDelivered(link.addr, 1)
			}
		}
		if blockStoredForFanIn(env.RawBlocks, pl) {
			fanInDGR(env, "block", pl)
		}
	case "headers":
		if env.Journal == nil {
			break
		}
		peerH := int32(0)
		if link != nil {
			if link.bestHeaderHeight > 0 && link.bestHeaderHeight <= int64(^uint32(0)>>1) {
				peerH = int32(link.bestHeaderHeight)
			} else if link.peer != nil {
				peerH = link.peer.StartHeight
			}
		}
		if env.BlockStore != nil && ShouldDropInboundHeaders(env.BlockStore, peerH) {
			break
		}
		nowUnix := clock.UnixNow()
		if env.BlockStore != nil {
			nowUnix = env.BlockStore.NetworkTimeUnix()
		}
		n, partial, err := ApplyHeadersMessage(env.Journal, env.Aux, p, pl, nowUnix, env.BlockStore)
		if err != nil {
			if strings.Contains(err.Error(), "fork deferred (marginal chain work") {
				break
			}
			if IsOrphanHeaderAnnouncement(err) {
				applog.Line("headers", fmt.Sprintf("relay %s: sendheaders does not connect; asking for path to announced tip", link.addr))
				MaybeContinueGetHeadersAfterInbound(mw, env.Journal, p, pl, n, partial, err)
				break
			}
			_, _, misbehave := InboundHeadersErrorPolicy(err)
			if misbehave && env.Misbehavior != nil {
				env.Misbehavior.Note(link.addr, misbehaviorInvalidHeaders, "invalid headers: "+err.Error())
			} else if IsHeaderRewindRetryErr(err) {
				applog.Line("headers", fmt.Sprintf("relay %s: %s", link.addr, err.Error()))
			}
			break
		}
		if n == 0 {
			MaybeContinueGetHeadersAfterInbound(mw, env.Journal, p, pl, n, partial, nil)
			if env.RawFill != nil && env.BlockStore != nil {
				known := relayPeerKnownHeight(link)
				lane := env.RawFill.peekLaneForAddr(link.addr)
				if relayPeerTooShortForBlocks(link, env.BlockStore) && !nearTipBodies(env.BlockStore) {
					if lane > 0 {
						env.RawFill.releaseLaneHeightsAbove(lane, known)
					}
				} else {
					if lane <= 0 {
						lane = env.RawFill.laneForAddr(link.addr)
					}
					env.RawFill.askBodiesNow(env.BlockStore, pm, mw, lane, known)
				}
			}
			break
		}
		if n > 0 {
			tip, _ := env.Journal.TipHeight()
			tipHash := ""
			if tip >= 0 && env.Journal != nil {
				if h80, err := env.Journal.ReadHeaderAt(tip); err == nil {
					tipHash = pow.BlockHashHex(h80)
				}
			}
			pm.NotePeerHeaders(link.addr, tip, tipHash)
			applog.Line("headers", fmt.Sprintf("relay %s: +%d header(s) (tip %d)", link.addr, n, tip))
			NoteHeadersAppended(n, tip)
			if pm.blockScorer != nil {
				pm.blockScorer.NoteHeadersDelivered(link.addr, n)
			}
			var utxo *store.UtxoCache
			if env.BlockStore != nil {
				utxo = env.BlockStore.Utxo
			}
			NotifyRPCTip(env.Journal, env.RawBlocks, utxo, env.TipWait)
			if env.RawFill != nil {
				env.RawFill.OnTipChanged(tip)
			}
			if n >= 2000 && !partial {
				MaybeContinueGetHeadersAfterInbound(mw, env.Journal, p, pl, n, partial, nil)
			}
			if env.RawFill != nil && env.BlockStore != nil {
				known := relayPeerKnownHeight(link)
				if tip > known {
					known = tip
				}
				env.RawFill.askBodiesNow(env.BlockStore, pm, mw, env.RawFill.laneForAddr(link.addr), known)
			}
		}
		fanInDGR(env, "headers", pl)
	case "reject":
		if rj, err := wire.DecodeRejectPayload(pl); err == nil {
			// BIP61 reject is advisory. Dogecoin peers send "rate limited free transaction"
			// and "bad-txns-inputs-spent" during normal relay. Scoring that banned the
			// peer after a handful of messages and the mempool stopped filling.
			applog.Line("net", "relay "+link.addr+" reject: "+rj.String())
		}
	default:
		if extMgr := pm.extensionManager(); extMgr != nil && handleExtensionP2P(extMgr, link.addr, cmd, pl, extensionSendFunc(mw, p.Magic)) {
			return
		}
	}
}

// blockStoredForFanIn reports whether a peer block passed validation and was
// stored, so relay clients only receive blocks this node accepted.
func blockStoredForFanIn(raw *store.RawBlockStore, pl []byte) bool {
	return raw != nil && len(pl) >= 80 && raw.Has(pow.BlockHashLE(pl[:80]))
}

func fanInDGR(env RelayEnv, cmd string, pl []byte) {
	if env.DGRFanIn != nil && len(pl) > 0 {
		env.DGRFanIn(cmd, pl)
	}
}

// relayHeaderCatchUpInterval is the per-relay getheaders cadence while the peer
// reports a higher tip than ours (or our tip is stale). Chase hard, but not so
// hard that a 2000-header reply is still streaming when the next poll goes out.
const relayHeaderCatchUpInterval = 500 * time.Millisecond

// relayHeaderPollNearTip is the per-relay backup getheaders cadence once our tip
// is fresh and the peer is not ahead. New blocks arrive by sendheaders/inv push on
// every relay (Core, btcd, memetracker all rely on that); the poll only covers a
// peer that lost the announcement. With 250ms per link the mesh sent several
// getheaders per second to peers that had nothing new, and each empty reply cost a
// read slot on links that should have been draining block payloads. At 2s, ~30
// relays still sent ~15 getheaders/s that peers answered with empty headers.
const relayHeaderPollNearTip = 30 * time.Second

// relayHeaderPollStaleTip is the per-relay cadence when our tip's nTime is old but
// this peer has not shown a higher tip. Dogecoin blocks often arrive minutes
// apart, so a stale nTime alone must not trigger the catch-up cadence.
const relayHeaderPollStaleTip = 10 * time.Second

// relayPeerKnownHeight is the best height this session has shown. Version
// nStartingHeight freezes at handshake. bestHeaderHeight moves when the peer
// delivers headers, which is the height getdata should trust.
func relayPeerKnownHeight(link *peerLink) int64 {
	if link == nil {
		return -1
	}
	h := int64(-1)
	if link.peer != nil && link.peer.StartHeight > 0 {
		h = int64(link.peer.StartHeight)
	}
	if link.bestHeaderHeight > h {
		h = link.bestHeaderHeight
	}
	return h
}

// relayPeerTooShortForBlocks is true when this peer's live height is still
// below the next body we need. A handshake height behind the header tip must
// not stop getdata after that peer has already sent us the newer headers.
func relayPeerTooShortForBlocks(link *peerLink, bs *BlockStoreCtx) bool {
	if link == nil || bs == nil {
		return false
	}
	want := blockFetchWantHeight(bs)
	if want < 0 {
		return false
	}
	h := relayPeerKnownHeight(link)
	if h <= 0 {
		return false
	}
	return h < want
}

// maybeRelayHeaderCatchUp sends getheaders on a live relay so mining tip-follow
// does not wait on a stale handshake nStartingHeight (MemeBlocks maybeFetch).
func maybeRelayHeaderCatchUp(env RelayEnv, link *peerLink, p chain.Params) {
	if env.Journal == nil || link == nil || link.mw == nil {
		return
	}
	tip, err := env.Journal.TipHeight()
	if err != nil || tip < 0 {
		return
	}
	peerH := int32(0)
	if link.bestHeaderHeight > 0 && link.bestHeaderHeight <= int64(^uint32(0)>>1) {
		peerH = int32(link.bestHeaderHeight)
	}
	if peerH <= 0 && link.peer != nil {
		peerH = link.peer.StartHeight
	}
	interval := relayHeaderPollNearTip
	if peerH > 0 && int64(peerH) > tip {
		interval = relayHeaderCatchUpInterval
	} else if HeaderTipStaleNow(env.Journal) {
		interval = relayHeaderPollStaleTip
	}
	if !link.lastHeaderFetch.IsZero() && time.Since(link.lastHeaderFetch) < interval {
		return
	}
	payload, err := encodeTopUpGetHeaders(env.Journal, p)
	if err != nil {
		return
	}
	if err := RequestHeadersTopUp(link.mw, payload); err != nil {
		return
	}
	link.lastHeaderFetch = time.Now()
}
