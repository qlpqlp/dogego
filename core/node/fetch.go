// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/clock"
	"dogego/consensus"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// rawBlockTipFetchPace is a short sleep between sequential getdata block fetches so a single
// outbound peer is less likely to drop the connection (large mainnet blocks + bursty traffic).
const rawBlockTipFetchPace = 15 * time.Millisecond

// DownloadHeaders performs headers-first sync on one P2P link. When headersOnly is true (parallel
// assist peers), block getdata interleave on that link is disabled so assist links stay header-only.
// If feeSink is non-nil, inbound feefilter messages during sync update it (BIP133-style rate in koinu per kB).
// If rbStore is non-nil and tipBackfill > 0, we optionally fetch the genesis raw block during long
// header sync (once). Tip-window backfill is deferred to after header sync (see node.Run) so we do
// not interleave thousands of getdata round-trips on the same TCP stream while the peer is still
// sending 2k-header batches - that pattern reliably triggers EOF / connection aborts.
func DownloadHeaders(ctx context.Context, w *MsgWriter, p chain.Params, j *store.HeaderJournal, aux *store.HeaderAuxJournal, feeSink *FeeFilterSet, bs *BlockStoreCtx, tipBackfill int, rawSync *progressiveRawState, peerStartHeight int32, feed *PeerDiscoveryFeed, headersOnly bool, headerScorer *BlockPeerScorer, book *AddrBook) error {
	conn := w.Conn()
	var didGenesisInterleave bool
	if j != nil {
		j.ReconcileCountCacheFromDisk()
	}
	localTip, _ := j.TipHeight()
	if deepHeaderCatchUp(localTip) {
		release, err := acquireDeepHeaderSyncOwner(w.PeerAddr)
		if err != nil {
			return err
		}
		defer release()
	}
	bodiesBehind := BodiesBehindHeaders(bs)
	if rawSync != nil && bs != nil && !headersOnly {
		rawSync.PrepareAtStartup(bs)
	}
	// Dedicated / headers-only sync sessions should not yield to body download.
	// They keep advancing the header pipeline independently.
	if !headersOnly && bs != nil && ShouldPauseHeaderCatchUpForBodyIBD(bs, peerStartHeight) {
		cont := bs.ContiguousRawHeight()
		applog.Line("headers", fmt.Sprintf("forward block IBD active (header tip %d, bodies through %d) - getheaders stays live for tip follow", localTip, cont))
	}
	if ShouldDeferHeaderSyncWhileBodiesLag(localTip, peerStartHeight, bodiesBehind) {
		cont := int64(-1)
		if bs != nil {
			cont = bs.ContiguousRawHeight()
		}
		applog.Line("headers", fmt.Sprintf("block download in parallel with header catch-up (header tip %d, peer height %d, contiguous bodies through %d)", localTip, peerStartHeight, cont))
	}
	maxRounds := headersSyncMaxRounds(localTip, peerStartHeight, bodiesBehind)
	if localTip > 0 && bodiesBehind {
		applog.Line("block", fmt.Sprintf("headers at height %d with block bodies behind - block-assist + forward getdata run in parallel with header catch-up (max header rounds %d)", localTip, maxRounds))
		if feed != nil {
			if err := w.Write("getaddr", nil); err != nil {
				applog.Line("net", "getaddr during header sync: "+err.Error())
			}
		}
	}
	tryInterleaveGenesisOnly := func() {
		if bs == nil || bs.Raw == nil || tipBackfill <= 0 || didGenesisInterleave || !NeedsGenesisBlock(bs) {
			if bs != nil && !NeedsGenesisBlock(bs) {
				didGenesisInterleave = true
			}
			return
		}
		applog.Line("block", "interleaved: fetching genesis raw block during header sync")
		if err := SyncGenesisRawBlock(ctx, w, p, bs); err != nil {
			applog.Line("block", "interleaved genesis: "+err.Error())
		}
		didGenesisInterleave = true
	}
	// Count inv noise between headers batches (logged once when the next headers message arrives).
	var invSinceHeaders int
	var invEntriesSinceHeaders int
	var lastHeadersReceived time.Time
	headerTipTime := int64(0)
	if localTip >= 0 && j != nil {
		headerTipTime = headerTipBlockTimeUnix(j, localTip)
	}
	nowUnix := time.Now().Unix()
	if bs != nil {
		nowUnix = bs.NetworkTimeUnix()
	}
	stallLimit := headerSyncStallLimit(localTip, peerStartHeight, bodiesBehind, headerTipTime, nowUnix)
	var headersIdleAnchor time.Time // set once; do not reset on getheaders retry or stall never fires
	var lastGetHeadersSent time.Time
	alreadyKnownStreak := 0
	bodyTimeoutStreak := 0
	skipAnnouncedHashStop := false
	// tipContinuation matches btcd handleHeadersMsg: after the first getheaders on a
	// link, ask with locator=[tipHash] only so peers cannot rematch behind tip.
	tipContinuation := false
	// Best height this headers peer has shown. Empty headers must not getdata
	// past it: that claim sat on the header lane and blocked every peer that
	// actually had the blocks (Core only requests blocks the peer has announced).
	peerKnown := int64(peerStartHeight)
	headerPeer := &peerLink{addr: w.PeerAddr}
outer:
	for round := 0; headersOnly || round < maxRounds; round++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		tipH, _ := j.TipHeight()
		var payload []byte
		var locLen int
		var requestCtx *HeaderRequestContext
		var err error
		// Initial round (and re-seed after rewind) uses a full locator like btcd
		// fetchHeaders / LatestBlockLocatorByHeader. Every later round continues
		// from the tip hash only - that is what keeps ltcd/btcd from freezing on
		// already-known 2000-windows during multi-million header IBD.
		if tipContinuation || (round > 0 && deepHeaderCatchUp(tipH)) {
			payload, requestCtx, err = encodeGetHeadersTipContinuationRequest(j, p)
			locLen = 1
			tipContinuation = true
		} else {
			stop := getheadersHashStopForPeer(announcedTipHashStop(j), skipAnnouncedHashStop || deepHeaderCatchUp(tipH))
			payload, requestCtx, err = encodeGetHeadersTowardRequest(j, p, stop)
			if requestCtx != nil {
				locLen = len(requestCtx.LocatorHeight)
			}
		}
		if err != nil {
			return err
		}
		if err := w.Write("getheaders", payload); err != nil {
			return err
		}
		lastGetHeadersSent = time.Now()
		if headersIdleAnchor.IsZero() {
			headersIdleAnchor = lastGetHeadersSent
		}
		applog.Line("headers", fmt.Sprintf("sent getheaders (sync round %d, locator %d hashes, local tip height %d)", round, locLen, tipH))
		for inner := 0; inner < 100000; inner++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			if headerWaitStalledBeforeFirstReply(headersIdleAnchor, lastHeadersReceived, stallLimit, time.Now()) {
				tipNow, _ := j.TipHeight()
				return fmt.Errorf("header sync stall: no headers for %s at tip %d (peer height %d)",
					time.Since(headersIdleAnchor).Round(time.Second), tipNow, peerStartHeight)
			}
			if !lastHeadersReceived.IsZero() {
				tipNow, _ := j.TipHeight()
				if since := time.Since(lastHeadersReceived); since > stallLimit {
					return fmt.Errorf("header sync stall: no headers for %s at tip %d (peer height %d)",
						since.Round(time.Second), tipNow, peerStartHeight)
				}
			}
			// Short busy-wait (MemeBlocks-style): resend getheaders on silence instead of
			// sitting on a long read that blocks peer rotation / background recovery slices.
			readWait := headerGetHeadersBusyWait
			_ = conn.SetReadDeadline(readDeadline(ctx, readWait))
			cmd, pl, err := w.ReadMessage()
			if err != nil {
				if IsBenignShutdownErr(err) {
					return err
				}
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					// SoftSeed / tip-plateau can flip ContiguousRawHeight to the journal tip
					// mid-session while progressive raw still has hole getdata work. Refresh
					// so a stale bodiesBehind=true cannot starve getheaders for minutes.
					if bs != nil {
						bodiesBehind = BodiesBehindHeaders(bs)
					}
					// headersOnly links (dedicated + parallel assist) must never interleave
					// body getdata: that starved getheaders on live (tip frozen at 453336
					// while the peer was busy serving blocks).
					if !headersOnly && bodiesBehind && rawSync != nil && bs != nil && rawSync.bodiesDownloadActive(bs) {
						bodyTimeoutStreak++
						// Live: dedicated sat in getdata-on-timeout while tip stayed at
						// 387336 for ~20m (peer at 6.38M). Resend getheaders after a few
						// body-only waits so header catch-up owns the link again.
						if bodyTimeoutStreak <= 2 {
							rawSync.requestBodiesAlongsideHeaders(w, p, bs, peerKnown)
							continue
						}
						applog.Line("headers", fmt.Sprintf("getheaders busy-wait: body getdata starved headers at tip %d; resending getheaders", tipH))
						bodyTimeoutStreak = 0
						continue outer
					}
					bodyTimeoutStreak = 0
					now := time.Now()
					if shouldRetryGetHeadersAfterTimeout(lastHeadersReceived, headersIdleAnchor, stallLimit, now) {
						applog.Line("headers", fmt.Sprintf("getheaders busy-wait timeout at tip %d; resending getheaders", tipH))
						continue outer
					}
					return fmt.Errorf("timeout waiting for headers")
				}
				return err
			}
			switch cmd {
			case "ping":
				if err := w.Write("pong", pl); err != nil {
					return err
				}
				// Non-headersOnly sessions may refill bodies on ping; assist/dedicated stay header-only.
				if !headersOnly && rawSync != nil && bs != nil {
					rawSync.askBodiesNow(bs, nil, w, headerAlongsideBodyLane, peerKnown)
				}
				continue
			case "notfound":
				if rawSync != nil {
					rawSync.releaseNotFoundBlocks(pl)
				}
				if !headersOnly && rawSync != nil && bs != nil {
					rawSync.askBodiesNow(bs, nil, w, headerAlongsideBodyLane, peerKnown)
				}
				continue
			case "cmpctblock":
				HandleInboundCmpctBlock(w, CmpctServeEnv{Block: bs}, headerPeer, pl)
				if !headersOnly && rawSync != nil && bs != nil {
					rawSync.askBodiesNow(bs, nil, w, headerAlongsideBodyLane, peerKnown)
				}
				continue
			case "blocktxn":
				HandleInboundBlockTxn(w, CmpctServeEnv{Block: bs}, headerPeer, pl)
				continue
			case "block":
				if headersOnly {
					// Assist/dedicated must ignore unsolicited blocks so getheaders stays first.
					continue
				}
				if rawSync != nil && rawSync.acceptHeaderPeerBlock(w, p, bs, pl) {
					bodiesBehind = BodiesBehindHeaders(bs)
					continue
				}
				applog.Line("net", fmt.Sprintf("while waiting for headers: block %d bytes (not an in-flight header-peer getdata)", len(pl)))
				continue
			case "headers":
				bodyTimeoutStreak = 0
				nowUnix := clock.UnixNow()
				if bs != nil {
					nowUnix = bs.NetworkTimeUnix()
				}
				count, partial, err := ApplyHeadersMessageWithRequest(j, aux, p, pl, nowUnix, bs, requestCtx)
				if err != nil {
					if IsHeaderRewindRetryErr(err) {
						applog.Line("headers", err.Error())
						if bs != nil {
							MaybeResetContiguousAfterHeaderRewind(bs)
						}
						lastHeadersReceived = time.Time{}
						// After a local rewind, re-seed with a full locator then resume tip continuation.
						tipContinuation = false
						continue outer
					}
					return err
				}
				if count == 0 {
					invSinceHeaders = 0
					invEntriesSinceHeaders = 0
					// A headers message with 0 new rows still counts as a reply. Inv/ping must
					// not be the only traffic that keeps this loop alive, but already-known
					// 2000-windows must not trip headerWaitStalledBeforeFirstReply.
					lastHeadersReceived = time.Now()
					headersIdleAnchor = lastHeadersReceived
					tipNow, _ := j.TipHeight()
					// Another accepted reply may have advanced or reorganized the shared
					// journal after this request was sent.  This response is stale work,
					// not evidence that the peer lacks our current tip.
					if headerRequestAnchorMoved(j, requestCtx) {
						alreadyKnownStreak = 0
						tipContinuation = true
						continue outer
					}
					// Tip-only locator (btcd continuation): already-stored means this peer
					// does not have our tip - rotate immediately instead of walking old windows.
					if tipContinuation && ShouldRetryGetHeadersAfterKnownWindow(partial) {
						return fmt.Errorf("peer returned already-stored headers after tip locator at height %d (peer height %d)", tipNow, peerStartHeight)
					}
					// Full-locator already-known: switch to tip continuation (btcd) so the
					// next round cannot rematch far behind tip again.
					if ShouldRetryGetHeadersAfterKnownWindow(partial) {
						alreadyKnownStreak++
						if alreadyKnownStreak <= maxAlreadyKnownHeaderRounds {
							applog.Line("headers", fmt.Sprintf("already-stored header window at tip %d (peer height %d); requesting tip-continuation getheaders", tipNow, peerStartHeight))
							tipContinuation = true
							continue outer
						}
					}
					alreadyKnownStreak = 0
					if !peerEmptyHeadersCaughtUp(tipNow, peerStartHeight) {
						return fmt.Errorf("peer returned empty headers at tip %d (peer height %d)", tipNow, peerStartHeight)
					}
					// Empty means this peer has nothing past our locator. Do not clear
					// hashLastUnknownBlock: other peers still need hashStop. Open-end the
					// next getheaders on THIS session so a hash this peer lacks cannot
					// hide the real next block.
					hadAnnounced := outstandingUnknownAnnounced()
					if hadAnnounced {
						skipAnnouncedHashStop = true
					}
					if !headersOnly && rawSync != nil && bs != nil {
						rawSync.requestBodiesAlongsideHeaders(w, p, bs, peerKnown)
					}
					if headersOnly {
						noteDedicatedEmptyHeadersPoll()
						// Live relays already poll getheaders. An empty reply at a fresh tip
						// is Core "caught up" - spinning here for 45s-3m hid new blocks
						// behind a stuck recovery/dedicated session.
						if peerEmptyHeadersCaughtUp(tipNow, peerStartHeight) && !HeaderTipStaleNow(j) {
							applog.Line("headers", fmt.Sprintf("dedicated tip-follow: empty headers at live tip %d; handing off to mesh", tipNow))
							return nil
						}
						if hadAnnounced {
							applog.Line("headers", fmt.Sprintf("dedicated tip-follow: empty headers at tip %d (announced hash not on this peer); polling open-ended", tipNow))
						} else {
							applog.Line("headers", fmt.Sprintf("dedicated tip-follow: empty headers at tip %d; polling again", tipNow))
						}
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(headerTopUpNearTip):
						}
						continue outer
					}
					applog.Line("headers", "peer returned empty headers list - chain tip caught up")
					return nil
				}
				alreadyKnownStreak = 0
				// btcd: after any accepted headers batch, continue with tip-only locator.
				tipContinuation = true
				if invSinceHeaders > 0 {
					applog.Line("headers", fmt.Sprintf("peer sent %d inv message(s) (%d inv entries) before this %d-header reply", invSinceHeaders, invEntriesSinceHeaders, count))
				}
				invSinceHeaders = 0
				invEntriesSinceHeaders = 0
				tip, _ := j.TipHeight()
				lastHeadersReceived = time.Now()
				headersIdleAnchor = lastHeadersReceived
				tipTime := headerTipBlockTimeUnix(j, tip)
				nowU := time.Now().Unix()
				if bs != nil {
					nowU = bs.NetworkTimeUnix()
				}
				stallLimit = headerSyncStallLimit(tip, peerStartHeight, bodiesBehind, tipTime, nowU)
				applog.Line("headers", fmt.Sprintf("received %d headers, validated & appended (tip height %d)", count, tip))
				NoteHeadersAppended(count, tip)
				if tip > peerKnown {
					peerKnown = tip
				}
				if pm := livePeerMgr.Load(); pm != nil && w != nil && w.PeerAddr != "" && tip >= 0 {
					pm.NotePeerHeaders(w.PeerAddr, tip, "")
				}
				if !headersOnly && rawSync != nil && bs != nil {
					rawSync.requestBodiesAlongsideHeaders(w, p, bs, peerKnown)
				}
				if headerScorer != nil && w.PeerAddr != "" {
					headerScorer.NoteHeadersDelivered(w.PeerAddr, count)
				}
				if rawSync != nil {
					rawSync.OnTipChanged(tip)
				}
				if partial {
					applog.Line("headers", fmt.Sprintf("peer returned partial batch (%d headers, <2000) - requesting next chunk via new getheaders", count))
					// Do not return: a small batch is normal mid-IBD; only an empty headers message means we are caught up.
					continue outer
				}
				// Genesis-only during IBD: tip-window getdata runs after DownloadHeaders in Run().
				if round%5 == 0 {
					tryInterleaveGenesisOnly()
				}
				continue outer
			case "reject":
				rj, err := wire.DecodeRejectPayload(pl)
				if err != nil {
					return fmt.Errorf("reject during headers sync (malformed): %w", err)
				}
				return fmt.Errorf("reject during headers sync: %s", rj.String())
			case "feefilter":
				fee, err := wire.DecodeFeeFilterPayload(pl)
				if err != nil {
					applog.Line("headers", "feefilter (malformed): "+err.Error())
				} else {
					if feeSink != nil {
						feeSink.Set("", fee)
					}
					applog.Line("net", fmt.Sprintf("peer feefilter: min relay fee rate %d (wire koinu per kB)", fee))
				}
				continue
			case "sendcmpct":
				if _, err := NoteSendCmpctEphemeral(pl); err != nil {
					applog.Line("headers", "sendcmpct: "+err.Error())
				}
				continue
			case "addr":
				if feed != nil {
					if n := feed.NoteFromAddrPayload(pl); n > 0 {
						applog.Line("net", fmt.Sprintf("header sync: learned %d addr(s) from peer", n))
					}
				}
				continue
			default:
				if cmd == "inv" {
					entries, err := wire.DecodeInvPayload(pl)
					if err != nil {
						applog.Line("headers", fmt.Sprintf("inv payload %d bytes (decode err: %v)", len(pl), err))
						continue
					}
					invSinceHeaders++
					invEntriesSinceHeaders += len(entries)
					if j != nil {
						followInvTip(nil, w, j, p, bs, rawSync, pl)
						if shouldSendGetHeadersFromInvDuringWait(lastGetHeadersSent, time.Now()) {
							applog.Line("headers", "inv while waiting for headers; resending getheaders toward announced tip")
							continue outer
						}
					}
					if !headersOnly && bs != nil && invBlockFetchWorthwhile(bs, entries) {
						HandleInvBlockFetchEntries(ctx, w, p, bs, entries)
					}
					continue
				}
				if isBenignHeaderSyncNoise(cmd) {
					continue
				}
				applog.Line("net", fmt.Sprintf("while waiting for headers: cmd=%q payload=%d bytes (ignored until headers/ping/reject)", cmd, len(pl)))
			}
		}
	}
	tip, _ := j.TipHeight()
	if maxRounds < 4096 {
		if peerStartHeight > 0 && int64(peerStartHeight) > tip+headerCatchUpPeerLead {
			if bodiesBehind {
				applog.Line("headers", fmt.Sprintf("deferring further headers at tip %d (peer height %d); background header catch-up required (Core IBD)", tip, peerStartHeight))
				return fmt.Errorf("header sync yielded at height %d (peer %d): background catch-up required", tip, peerStartHeight)
			}
			return fmt.Errorf("header sync incomplete at height %d (peer reports %d): connect again or wait for block catch-up before more headers", tip, peerStartHeight)
		}
		applog.Line("headers", fmt.Sprintf("header sync round limit (%d) at tip %d; block body download continues", maxRounds, tip))
	}
	return nil
}

func deadlineFromCtx(ctx context.Context, fallback time.Duration) time.Time {
	if dl, ok := ctx.Deadline(); ok {
		return dl
	}
	return time.Now().Add(fallback)
}

// readDeadline caps the socket wait at wait, while still honoring an sooner ctx deadline
// (candidate/pass cancel). Using deadlineFromCtx alone made "5s busy-wait" actually wait
// for the full candidate timeout and blocked getheaders retries / peer rotation.
func readDeadline(ctx context.Context, wait time.Duration) time.Time {
	want := time.Now().Add(wait)
	if ctx == nil {
		return want
	}
	if dl, ok := ctx.Deadline(); ok && dl.Before(want) {
		return dl
	}
	return want
}

// readNextP2PMessage reads one frame on w but returns when ctx expires (wakes the
// blocked read by moving the deadline, never by closing the conn).
func readNextP2PMessage(ctx context.Context, w *MsgWriter, batchEnd time.Time) (string, []byte, error) {
	type msgResult struct {
		cmd string
		pl  []byte
		err error
	}
	conn := w.Conn()
	ch := make(chan msgResult, 1)
	go func() {
		_ = conn.SetReadDeadline(batchBlockReadDeadline(batchEnd))
		cmd, pl, err := w.ReadMessage()
		ch <- msgResult{cmd, pl, err}
	}()
	select {
	case <-ctx.Done():
		// Wake the blocked ReadMessage without tearing down the TCP session.
		// Close() here aborted every download peer when endBatch cancelled the
		// getdata context (Windows WSASend abort; inflight dropped to 0).
		if conn != nil {
			_ = conn.SetReadDeadline(time.Now())
		}
		// The abandoned read may still complete a whole frame (a block that
		// landed as the batch ended). Hand it back to the link so the next
		// consumer on this socket sees it instead of losing it.
		go func() {
			r := <-ch
			if r.err == nil {
				w.PushBackMessage(r.cmd, r.pl)
			}
		}()
		return "", nil, ctx.Err()
	case r := <-ch:
		return r.cmd, r.pl, r.err
	}
}

// isBenignHeaderSyncNoise identifies P2P chatter that is normal while waiting for the next "headers"
// reply; logging each message floods the UI/debug log without helping diagnosis.
func isBenignHeaderSyncNoise(cmd string) bool {
	switch cmd {
	case "sendheaders", "addr", "getheaders":
		return true
	default:
		return false
	}
}

const (
	genesisFetchMaxReads    = 32
	genesisFetchReadTimeout = 12 * time.Second
)

// requestInvBlockBody asks for one block and does not read the socket.
// The peer's message loop stores the later "block" message.
func requestInvBlockBody(w *MsgWriter, want [32]byte, invType uint32) error {
	if w == nil {
		return nil
	}
	if invType == 0 {
		invType = wire.InvTypeBlock
	}
	pl, err := wire.EncodeGetData([]wire.InvEntry{{Type: invType, Hash: want}})
	if err != nil {
		return err
	}
	if err := w.Write("getdata", pl); err != nil {
		return err
	}
	applog.Line("block", fmt.Sprintf("getdata for block %x (payload %d bytes)", want[:8], len(pl)))
	return nil
}

// fetchAndStoreRawBlock requests one block by id, validates, and stores via BlockStoreCtx.
func fetchAndStoreRawBlock(ctx context.Context, w *MsgWriter, p chain.Params, want [32]byte, bs *BlockStoreCtx, heightHint int64) error {
	if bs == nil || bs.Raw == nil {
		return nil
	}
	height := resolveFetchHeight(bs, want, heightHint)
	if bs.rawBodyPresent(want, height) {
		return nil
	}
	return fetchAndStoreRawBlockInv(ctx, w, p, want, bs, wire.InvTypeBlock, 500, 60*time.Second, height)
}

// resolveFetchHeight prefers the height the caller already knows. The journal fallback is a
// tip->genesis SHA256d scan, so it must never run for a frontier hash during body IBD.
func resolveFetchHeight(bs *BlockStoreCtx, want [32]byte, heightHint int64) int64 {
	if heightHint >= 0 {
		return heightHint
	}
	if bs == nil || bs.Journal == nil || BodiesBehindHeaders(bs) {
		return -1
	}
	if h, err := bs.Journal.HeightByBlockHashLE(want); err == nil {
		return h
	}
	return -1
}

func fetchAndStoreRawBlockInv(ctx context.Context, w *MsgWriter, p chain.Params, want [32]byte, bs *BlockStoreCtx, invType uint32, maxReads int, readTimeout time.Duration, heightHint int64) error {
	if bs == nil || bs.Raw == nil {
		return nil
	}
	height := resolveFetchHeight(bs, want, heightHint)
	if bs.rawBodyPresent(want, height) {
		return nil
	}
	if height < 0 {
		// Headers-first: never steal the read loop for a hash the journal does not know.
		return nil
	}
	// Allow explicit genesis fetch during forward IBD; chainActive cannot advance from -1 without height 0.
	if (BodiesBehindHeaders(bs) || BlockDownloadDeferredForHeaders(bs)) && height != 0 {
		return fmt.Errorf("deferred during forward block IBD")
	}
	conn := w.Conn()
	pl, err := wire.EncodeGetData([]wire.InvEntry{{Type: invType, Hash: want}})
	if err != nil {
		return err
	}
	if err := w.Write("getdata", pl); err != nil {
		return err
	}
	applog.Line("block", fmt.Sprintf("getdata for block %x (payload %d bytes)", want[:8], len(pl)))
	if maxReads < 1 {
		maxReads = 1
	}
	if readTimeout <= 0 {
		readTimeout = 60 * time.Second
	}
	for i := 0; i < maxReads; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if i > 0 && i%8 == 0 {
			applog.Line("block", fmt.Sprintf("still waiting for block %x… (read %d/%d on %s)", want[:4], i, maxReads, w.PeerAddr))
		}
		_ = conn.SetReadDeadline(deadlineFromCtx(ctx, readTimeout))
		cmd, payload, err := w.ReadMessage()
		if err != nil {
			return err
		}
		switch cmd {
		case "ping":
			if err := w.Write("pong", payload); err != nil {
				return err
			}
		case "headers":
			if bs.Journal != nil {
				n, _, herr := ApplyHeadersMessage(bs.Journal, bs.Aux, p, payload, bs.NetworkTimeUnix(), bs)
				if herr != nil {
					applog.Line("headers", "headers while waiting for block: "+herr.Error())
				} else if n > 0 {
					applog.Line("headers", fmt.Sprintf("applied %d header(s) while waiting for block %x", n, want[:4]))
				}
			}
		case "block":
			if err := bs.StoreValidatedBlock(want, payload); err != nil {
				applog.Line("block", fmt.Sprintf("block store %x…: %v%s", want[:4], err, consensus.LegacySubsidyBugHint(err)))
				if strings.Contains(err.Error(), "not in header chain") {
					return err
				}
				continue
			}
			notifyBlockFromPeer(bs, w.PeerAddr, want, height)
			return nil
		case "notfound":
			entries, err := wire.DecodeInvPayload(payload)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.Hash == want && (e.Type == wire.InvTypeBlock || e.Type == wire.InvTypeWitnessBlock) {
					return fmt.Errorf("notfound for block %x", want)
				}
			}
		case "reject":
			rj, err := wire.DecodeRejectPayload(payload)
			if err != nil {
				return fmt.Errorf("reject before block (malformed): %w", err)
			}
			return fmt.Errorf("reject before block: %s", rj.String())
		default:
			if isBenignBlockFetchNoise(cmd) {
				continue
			}
		}
	}
	return fmt.Errorf("timeout: no valid block for %x", want)
}

func isBenignBlockFetchNoise(cmd string) bool {
	switch cmd {
	case "inv", "tx", "sendheaders", "sendcmpct", "feefilter", "addr",
		"cmpctblock", "blocktxn", "getheaders", "pong":
		return true
	default:
		return false
	}
}

// fetchAndStoreRawBlocksBatch requests multiple blocks in one getdata and stores each "block" reply.
// heights, when len(heights)==len(wants), avoids O(tip) hash scans during forward IBD.
// hooks, when set, pipelines another getdata before the current request drains (ltcd minInFlightBlocks).
type getdataBatchHooks struct {
	OnStored func(height int64)
	Refill   func(pending int) (hashes [][32]byte, heights []int64)
	// RefillBelow requests more getdata when pending drops under this (0 = minInFlightBlocks).
	RefillBelow int
	// ProgressDownloadTimeout returns the in-flight window while this lane is still delivering (body IBD).
	ProgressDownloadTimeout func() time.Duration
}

// advanceBatchDeadline moves the getdata read deadline forward only when this
// batch is allowed to stay open. A batch that still owes contiguous+1, or that
// never included it, must keep its original deadline so the hole can be asked
// again. Refreshing it on every ahead block left assist sessions inside one
// getdata for the rest of the run (live: contiguous frozen, no deadline log).
func advanceBatchDeadline(batchDL, now time.Time, extend bool, limit time.Duration) time.Time {
	if !extend || limit <= 0 {
		return batchDL
	}
	next := now.Add(limit)
	if !next.After(batchDL) {
		return batchDL
	}
	return next
}

// batchMayExtendDeadline is false while this getdata still owes the contiguous
// hole, or never included it. Ahead blocks must not refresh the deadline forever.
func batchMayExtendDeadline(bs *BlockStoreCtx, pending map[[32]byte]struct{}, hashHeights map[[32]byte]int64) bool {
	if bs == nil || !BodiesBehindHeaders(bs) {
		return true
	}
	cont := bs.ContiguousRawHeight()
	hole := cont + 1
	if cont < 0 {
		hole = 0
	}
	sawHole := false
	for h, ht := range hashHeights {
		if ht != hole {
			continue
		}
		sawHole = true
		if pending != nil {
			if _, ok := pending[h]; ok {
				return false
			}
		}
	}
	return sawHole
}

func batchDownloadLimit(bs *BlockStoreCtx, syncLanes int, hooks *getdataBatchHooks) time.Duration {
	limit := EffectiveBlockDownloadTimeout(bs, syncLanes)
	if hooks != nil && hooks.ProgressDownloadTimeout != nil {
		if d := hooks.ProgressDownloadTimeout(); d > limit {
			return d
		}
	}
	return limit
}

// storeInboundBlockBody writes a full block if the header journal knows its height.
// Used for claimed getdata, assist drain leftovers, and late replies after refill.
func storeInboundBlockBody(bs *BlockStoreCtx, payload []byte, heightHint int64) (height int64, stored bool) {
	if bs == nil || bs.Raw == nil || len(payload) < 80 {
		return -1, false
	}
	got := pow.BlockHashLE(payload[:80])
	height = heightHint
	downloadFirst := BodiesBehindHeaders(bs)
	// In download-first IBD we can stage raw bytes without knowing the exact
	// height. Avoid expensive HeaderJournal hash->height scans while downloading.
	if height < 0 && !downloadFirst && bs.Journal != nil {
		if ht, err := bs.Journal.HeightByBlockHashLE(got); err == nil {
			height = ht
		}
	}
	if height < 0 {
		return -1, false
	}
	if bs.rawBodyPresent(got, height) {
		// The body is already durable. Report success so the caller extends
		// contiguous coverage instead of dropping the lease and asking again.
		bs.extendContiguousIfNextStored()
		return height, true
	}
	// During download-first IBD, keep getdata/download independent from consensus/chain insertion.
	// Stage raw bytes + contiguous coverage now; full validation happens later during connect.
	var err error
	if downloadFirst {
		err = bs.StageDownloadedBlockAtHeight(got, payload, height)
	} else {
		err = bs.StoreValidatedBlockAtHeight(got, payload, height)
	}
	if err != nil {
		return height, false
	}
	return height, true
}

func fetchAndStoreRawBlocksBatch(ctx context.Context, w *MsgWriter, p chain.Params, wants [][32]byte, heights []int64, bs *BlockStoreCtx, syncLanes int, hooks *getdataBatchHooks) (int, error) {
	hashHeights := batchHashHeights(wants, heights)
	invOrder := blockFetchInvTypes(p)
	stored := 0
	var lastErr error
	perTry := EffectiveBlockDownloadTimeout(bs, syncLanes)
	if len(invOrder) > 1 {
		perTry = perTry / time.Duration(len(invOrder))
		if perTry < 45*time.Second {
			perTry = 45 * time.Second
		}
	}
	for _, invType := range invOrder {
		still, stillHeights := wantsMissingRaw(bs, wants, heights, hashHeights)
		if len(still) == 0 {
			return stored, lastErr
		}
		tryCtx := ctx
		cancelTry := func() {}
		if hooks == nil {
			var cancel context.CancelFunc
			tryCtx, cancel = context.WithTimeout(ctx, perTry)
			cancelTry = cancel
		}
		n, err := fetchAndStoreRawBlocksBatchInv(tryCtx, w, p, still, batchHashHeights(still, stillHeights), bs, invType, syncLanes, hooks)
		cancelTry()
		stored += n
		if err != nil {
			lastErr = err
		}
	}
	return stored, lastErr
}

func applyGetDataRefill(w *MsgWriter, pending map[[32]byte]struct{}, hashHeights map[[32]byte]int64, invType uint32, hooks *getdataBatchHooks) (int, error) {
	if w == nil || hooks == nil || hooks.Refill == nil || pending == nil {
		return 0, nil
	}
	below := hooks.RefillBelow
	if below < 1 {
		below = minInFlightBlocks
	}
	if len(pending) >= below {
		return 0, nil
	}
	hashes, heights := hooks.Refill(len(pending))
	if len(hashes) == 0 {
		return 0, nil
	}
	// If the refiller returns a mismatched (hashes, heights) length, only use the
	// portion where heights are known. Writing synthetic "-1" heights into the
	// map forces expensive HeaderJournal hash->height scans later.
	if len(heights) < len(hashes) {
		hashes = hashes[:len(heights)]
	}
	fresh := make([]wire.InvEntry, 0, len(hashes))
	for i, h := range hashes {
		if _, already := pending[h]; already {
			continue
		}
		ht := heights[i]
		// Only set the mapping when height is known.
		if hashHeights != nil && ht >= 0 {
			hashHeights[h] = ht
		}
		pending[h] = struct{}{}
		fresh = append(fresh, wire.InvEntry{Type: invType, Hash: h})
	}
	if len(fresh) == 0 {
		return 0, nil
	}
	pl, err := wire.EncodeGetData(fresh)
	if err != nil {
		return 0, err
	}
	if err := w.Write("getdata", pl); err != nil {
		return 0, err
	}
	peer := w.PeerAddr
	applog.Line("block", fmt.Sprintf("getdata refill +%d block(s) on %s (%d in flight)", len(fresh), peer, len(pending)))
	return len(fresh), nil
}

func wantsMissingRaw(bs *BlockStoreCtx, wants [][32]byte, heights []int64, hashHeights map[[32]byte]int64) (still [][32]byte, stillHeights []int64) {
	for i, h := range wants {
		height := int64(-1)
		if hashHeights != nil {
			if ht, ok := hashHeights[h]; ok {
				height = ht
			}
		}
		if height < 0 && heights != nil && i < len(heights) {
			height = heights[i]
		}
		if bs.Raw == nil || !bs.rawBodyPresent(h, height) {
			still = append(still, h)
			stillHeights = append(stillHeights, height)
		}
	}
	return still, stillHeights
}

func batchHashHeights(wants [][32]byte, heights []int64) map[[32]byte]int64 {
	m := make(map[[32]byte]int64, len(wants))
	for i, h := range wants {
		if heights != nil && i < len(heights) && heights[i] >= 0 {
			m[h] = heights[i]
		}
	}
	return m
}

func fetchAndStoreRawBlocksBatchInv(ctx context.Context, w *MsgWriter, p chain.Params, wants [][32]byte, hashHeights map[[32]byte]int64, bs *BlockStoreCtx, invType uint32, syncLanes int, hooks *getdataBatchHooks) (int, error) {
	if bs == nil || bs.Raw == nil || len(wants) == 0 {
		return 0, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	pending := make(map[[32]byte]struct{}, len(wants))
	entries := make([]wire.InvEntry, 0, len(wants))
	for _, h := range wants {
		height := int64(-1)
		if hashHeights != nil {
			if ht, ok := hashHeights[h]; ok {
				height = ht
			}
		}
		if bs.rawBodyPresent(h, height) {
			if hooks != nil && hooks.OnStored != nil && height >= 0 {
				hooks.OnStored(height)
			}
			continue
		}
		pending[h] = struct{}{}
		entries = append(entries, wire.InvEntry{Type: invType, Hash: h})
	}
	if len(entries) == 0 {
		return 0, nil
	}
	conn := w.Conn()
	pl, err := wire.EncodeGetData(entries)
	if err != nil {
		return 0, err
	}
	if err := w.Write("getdata", pl); err != nil {
		return 0, err
	}
	if invType == wire.InvTypeWitnessBlock {
		applog.Line("block", fmt.Sprintf("batched getdata (MSG_WITNESS_BLOCK) for %d block(s) on %s", len(entries), w.PeerAddr))
	} else {
		applog.Line("block", fmt.Sprintf("batched getdata (MSG_BLOCK) for %d block(s) on %s", len(entries), w.PeerAddr))
	}
	stored := 0
	stubRejects := 0
	requested := len(entries)
	var ignoredCmds []string
	maxReads := 500 * requested

	var storedAtomic atomic.Int64
	var stubRejectsAtomic atomic.Int64

	// Decouple socket read-loop from block storage/validation.
	// Without this, a slow StoreValidatedBlockAtHeight can stall message reads and
	// cause getdata refill/starvation.
	workerCount := syncLanes
	if workerCount < 1 {
		workerCount = 1
	}
	jobQueueCap := syncLanes * 32
	if jobQueueCap < 64 {
		jobQueueCap = 64
	}
	if jobQueueCap > 512 {
		jobQueueCap = 512
	}
	type storeJob struct {
		got     [32]byte
		height  int64
		payload []byte
	}
	jobs := make(chan storeJob, jobQueueCap)

	type storeResult struct {
		got      [32]byte
		height   int64
		stored   bool
		stub     bool
		fatalErr error
	}
	results := make(chan storeResult, jobQueueCap)

	var workersWG sync.WaitGroup
	var fatalMu sync.Mutex
	var fatalErr error
	setFatal := func(err error) {
		if err == nil {
			return
		}
		fatalMu.Lock()
		if fatalErr == nil {
			fatalErr = err
			cancel()
		}
		fatalMu.Unlock()
	}

	var consumerWG sync.WaitGroup
	consumerWG.Add(1)
	go func() {
		defer consumerWG.Done()
		for res := range results {
			if res.fatalErr != nil {
				setFatal(res.fatalErr)
				continue
			}
			if res.stub {
				stubRejectsAtomic.Add(1)
				continue
			}
			if res.stored {
				storedAtomic.Add(1)
				notifyBlockFromPeer(bs, w.PeerAddr, res.got, res.height)
				if hooks != nil && hooks.OnStored != nil {
					hooks.OnStored(res.height)
				}
			}
		}
	}()

	workersWG.Add(workerCount)
	for wid := 0; wid < workerCount; wid++ {
		go func(workerID int) {
			defer workersWG.Done()
			for job := range jobs {
				if ctx.Err() != nil {
					return
				}
				var err error
				// If bodies are still behind headers, treat getdata as "download-only":
				// stage raw bytes and defer full validation/ConnectBlock until ordered connect.
				if bs != nil && BodiesBehindHeaders(bs) {
					err = bs.StageDownloadedBlockAtHeight(job.got, job.payload, job.height)
				} else {
					err = bs.StoreValidatedBlockAtHeight(job.got, job.payload, job.height)
				}
				if err == nil {
					select {
					case results <- storeResult{got: job.got, height: job.height, stored: true}:
					case <-ctx.Done():
						return
					}
					continue
				}
				// Undersized stub blocks are a common transient mismatch; treat as non-fatal.
				if strings.Contains(err.Error(), "too short") {
					select {
					case results <- storeResult{stub: true}:
					case <-ctx.Done():
						return
					}
					continue
				}
				applog.Line("block", fmt.Sprintf("batched block store %x… (worker %d) failed: %v%s", job.got[:4], workerID, err, consensus.LegacySubsidyBugHint(err)))
				select {
				case results <- storeResult{fatalErr: err}:
				case <-ctx.Done():
				}
				return
			}
		}(wid)
	}
	enqueueRefill := func() error {
		added, err := applyGetDataRefill(w, pending, hashHeights, invType, hooks)
		if err != nil {
			return err
		}
		if added > 0 {
			requested += added
			maxReads += 500 * added
		}
		return nil
	}
	if err := enqueueRefill(); err != nil {
		cancel()
		close(jobs)
		workersWG.Wait()
		close(results)
		consumerWG.Wait()
		return 0, err
	}
	batchDL := time.Now().Add(batchDownloadLimit(bs, syncLanes, hooks))
	abortBatch := make(chan struct{})
	wakeRead := func() {
		if conn != nil {
			_ = conn.SetReadDeadline(time.Now())
		}
	}
	go func() {
		select {
		case <-ctx.Done():
			// Do not Close the TCP session: endBatch() cancels this ctx after every
			// getdata, and Close was aborting all download peers (Windows wsasend abort).
			wakeRead()
		case <-abortBatch:
		}
	}()
	hardTimer := time.AfterFunc(time.Until(batchDL)+250*time.Millisecond, wakeRead)
	defer func() {
		close(abortBatch)
		hardTimer.Stop()
	}()
	var ctxErr error
READLOOP:
	for i := 0; i < maxReads && len(pending) > 0; i++ {
		select {
		case <-ctx.Done():
			ctxErr = ctx.Err()
			break READLOOP
		default:
		}
		if time.Now().After(batchDL) {
			if len(pending) > 0 {
				applog.Line("block", fmt.Sprintf("getdata batch deadline expired with %d/%d block(s) still pending on %s", len(pending), requested, w.PeerAddr))
			}
			break
		}
		_ = conn.SetReadDeadline(batchBlockReadDeadline(batchDL))
		cmd, payload, err := readNextP2PMessage(ctx, w, batchDL)
		if err != nil {
			ctxErr = err
			cancel()
			break READLOOP
		}
		switch cmd {
		case "ping":
			if err := w.Write("pong", payload); err != nil {
				ctxErr = err
				cancel()
				break READLOOP
			}
		case "block":
			if len(payload) < 80 {
				continue
			}
			got := pow.BlockHashLE(payload[:80])
			if _, ok := pending[got]; !ok {
				hint := int64(-1)
				if hashHeights != nil {
					if h, ok := hashHeights[got]; ok {
						hint = h
					}
				}
				if ht, storedLate := storeInboundBlockBody(bs, payload, hint); storedLate {
					storedAtomic.Add(1)
					if hooks != nil && hooks.OnStored != nil && ht >= 0 {
						hooks.OnStored(ht)
					}
					continue
				}
				if len(ignoredCmds) < 4 {
					ignoredCmds = append(ignoredCmds, fmt.Sprintf("block %x… (%d B)", got[:4], len(payload)))
				}
				continue
			}
			height := hashHeights[got]
			if hashHeights != nil {
				if h, ok := hashHeights[got]; ok {
					height = h
				} else {
					height = -1
				}
			} else {
				height = -1
			}
			if height < 0 {
				applog.Line("block", fmt.Sprintf("batched block %x… (%d B): no claim height; skipping", got[:4], len(payload)))
				delete(pending, got)
				continue
			}
			delete(pending, got)
			payloadCopy := append([]byte(nil), payload...)
			select {
			case jobs <- storeJob{got: got, height: height, payload: payloadCopy}:
			case <-ctx.Done():
				ctxErr = ctx.Err()
				break READLOOP
			}
			// Extend only after contiguous+1 from this batch has arrived. The previous
			// else branch still set batchDL = now+timeout on every ahead block, so a
			// batch that owed the hole never expired.
			extend := batchMayExtendDeadline(bs, pending, hashHeights) && shouldAggressiveBodyFetch(bs)
			limit := time.Duration(0)
			if extend && hooks != nil && hooks.ProgressDownloadTimeout != nil {
				limit = batchDownloadLimit(bs, syncLanes, hooks)
			}
			nextDL := advanceBatchDeadline(batchDL, time.Now(), extend, limit)
			if nextDL.After(batchDL) {
				batchDL = nextDL
				hardTimer.Reset(time.Until(batchDL) + 250*time.Millisecond)
			}
			if err := enqueueRefill(); err != nil {
				ctxErr = err
				cancel()
				break READLOOP
			}
		case "headers":
			if bs != nil && bs.Journal != nil {
				nowUnix := bs.NetworkTimeUnix()
				nHdr, _, herr := ApplyHeadersMessage(bs.Journal, bs.Aux, p, payload, nowUnix, bs)
				if herr != nil {
					applog.Line("headers", "headers during block getdata: "+herr.Error())
				} else if nHdr > 0 {
					applog.Line("headers", fmt.Sprintf("applied %d header(s) during block getdata (tip follow must not wait for the batch)", nHdr))
				}
			}
		case "notfound":
			nf, err := wire.DecodeInvPayload(payload)
			if err != nil {
				continue
			}
			for _, e := range nf {
				if e.Type == invType || e.Type == wire.InvTypeBlock || e.Type == wire.InvTypeWitnessBlock {
					delete(pending, e.Hash)
				}
			}
			if err := enqueueRefill(); err != nil {
				ctxErr = err
				cancel()
				break READLOOP
			}
		case "reject":
			rj, err := wire.DecodeRejectPayload(payload)
			if err != nil {
				ctxErr = fmt.Errorf("reject before block (malformed): %w", err)
				cancel()
				break READLOOP
			}
			ctxErr = fmt.Errorf("reject before block: %s", rj.String())
			cancel()
			break READLOOP
		default:
			if isBenignBlockFetchNoise(cmd) {
				continue
			}
			if len(ignoredCmds) < 6 {
				ignoredCmds = append(ignoredCmds, cmd)
			}
		}
	}

	// Stop workers and wait for queued jobs.
	close(jobs)
	workersWG.Wait()
	close(results)
	consumerWG.Wait()

	stored = int(storedAtomic.Load())
	stubRejects = int(stubRejectsAtomic.Load())

	fatalMu.Lock()
	fErr := fatalErr
	fatalMu.Unlock()
	if fErr != nil {
		return stored, fErr
	}
	if ctxErr != nil {
		return stored, ctxErr
	}

	if stored == 0 && requested > 0 {
		msg := fmt.Sprintf("batch incomplete: 0/%d block(s) stored", requested)
		if len(pending) > 0 {
			msg = fmt.Sprintf("batch incomplete: %d/%d block(s) missing (notfound or timeout)", len(pending), requested)
		}
		if stubRejects > 0 {
			msg += fmt.Sprintf("; rejected %d undersized stub(s)", stubRejects)
		}
		if len(ignoredCmds) > 0 {
			msg += "; also saw: " + strings.Join(ignoredCmds, ", ")
		}
		return stored, fmt.Errorf("%s", msg)
	}
	return stored, nil
}

// maxInvBlockFetchPerMessage limits getdata traffic when reacting to inv bursts.
const maxInvBlockFetchPerMessage = 16

// HandleInvBlockFetch reacts to block inventory: requests missing blocks via getdata (best-effort).
func HandleInvBlockFetch(ctx context.Context, w *MsgWriter, p chain.Params, bs *BlockStoreCtx, invPayload []byte) {
	if bs == nil || bs.Raw == nil {
		return
	}
	entries, err := wire.DecodeInvPayload(invPayload)
	if err != nil {
		return
	}
	HandleInvBlockFetchEntries(ctx, w, p, bs, entries)
}

// HandleInvBlockFetchEntries schedules getdata for missing block inv vectors (capped per message).
func HandleInvBlockFetchEntries(ctx context.Context, w *MsgWriter, p chain.Params, bs *BlockStoreCtx, entries []wire.InvEntry) {
	if bs == nil || bs.Raw == nil || len(entries) == 0 {
		return
	}
	var nBlk, nTx, nOther int
	for _, e := range entries {
		switch e.Type {
		case wire.InvTypeBlock, wire.InvTypeWitnessBlock:
			nBlk++
		case wire.InvTypeTx, wire.InvTypeWitnessTx:
			nTx++
		default:
			nOther++
		}
	}
	if nBlk > 0 {
		if !invBlockFetchWorthwhile(bs, entries) {
			return
		}
		applog.Line("block", fmt.Sprintf("inv: %d block(s), %d tx inv(s), %d other; scheduling getdata for blocks (capped)", nBlk, nTx, nOther))
	} else if nTx > 0 && !ShouldSuppressInvTxFetchDuringIBD(bs) {
		applog.Trace("mempool", fmt.Sprintf("inv: %d tx advertisement(s); getdata handled in steady-state loop (capped)", nTx))
	}
	done := 0
	for _, e := range entries {
		if done >= maxInvBlockFetchPerMessage {
			return
		}
		switch e.Type {
		case wire.InvTypeBlock, wire.InvTypeWitnessBlock:
			height := int64(-1)
			if bs.Journal != nil {
				if h, err := bs.Journal.HeightByBlockHashLE(e.Hash); err == nil {
					height = h
				}
			}
			if bs.rawBodyPresent(e.Hash, height) {
				continue
			}
			if ShouldDeferInvBlockFetch(bs, e.Hash) {
				continue
			}
			done++
			// Write getdata and return to the peer read loop. Reading the block
			// here stole that loop for up to 500 messages and dropped every tx
			// and inv as "noise" until the block showed up (Core never reads
			// inside the inv handler). The normal "block" case stores the body.
			if err := requestInvBlockBody(w, e.Hash, e.Type); err != nil {
				if ctx.Err() != nil || IsBenignShutdownErr(err) {
					return
				}
				applog.Line("block", fmt.Sprintf("inv block getdata %x: %v", e.Hash[:8], err))
				if isPermanentFetchErr(err) {
					return
				}
			}
		default:
		}
	}
}

// SyncGenesisRawBlock ensures genesis is stored (chainparams first, then optional P2P getdata fallback).
func SyncGenesisRawBlock(ctx context.Context, w *MsgWriter, p chain.Params, bs *BlockStoreCtx) error {
	if bs == nil || bs.Raw == nil || bs.Journal == nil {
		return nil
	}
	if err := EnsureLocalGenesis(bs); err != nil {
		applog.Line("block", "local genesis: "+err.Error())
	}
	if !NeedsGenesisBlock(bs) {
		return nil
	}
	if w == nil {
		return fmt.Errorf("genesis block missing and no peer connection for getdata fallback")
	}
	if store.HasStoredBodyAtHeight(bs.Journal, bs.Raw, 0, bs.chainNet()) {
		return nil
	}
	h0, err := bs.Journal.ReadHeaderAt(0)
	if err != nil {
		return err
	}
	want := pow.BlockHashLE(h0)
	errB := fetchAndStoreRawBlockInv(ctx, w, p, want, bs, wire.InvTypeBlock, genesisFetchMaxReads, genesisFetchReadTimeout, 0)
	if errB == nil {
		if store.HasStoredBodyAtHeight(bs.Journal, bs.Raw, 0, bs.chainNet()) {
			return nil
		}
		return fmt.Errorf("genesis fetch: stored payload too small for mainnet")
	}
	if strings.Contains(strings.ToLower(errB.Error()), "notfound") {
		errB = fmt.Errorf("%w: %v", ErrGenesisPeerNotFound, errB)
	}
	if isPermanentFetchErr(errB) {
		return errB
	}
	errW := fetchAndStoreRawBlockInv(ctx, w, p, want, bs, wire.InvTypeWitnessBlock, genesisFetchMaxReads, genesisFetchReadTimeout, 0)
	if errW == nil {
		if store.HasStoredBodyAtHeight(bs.Journal, bs.Raw, 0, bs.chainNet()) {
			return nil
		}
		return fmt.Errorf("genesis fetch: stored payload too small for mainnet")
	}
	if strings.Contains(strings.ToLower(errW.Error()), "notfound") {
		return fmt.Errorf("%w: %v", ErrGenesisPeerNotFound, errW)
	}
	if isPermanentFetchErr(errW) {
		return errW
	}
	return errB
}

// tipBackfillRange returns the lowest height to fetch for a tip-aligned batch (inclusive), or ok=false if none.
func tipBackfillRange(tip int64, maxHeights int) (start int64, ok bool) {
	if tip < 1 || maxHeights <= 0 {
		return 0, false
	}
	start = tip - int64(maxHeights) + 1
	if start < 1 {
		start = 1
	}
	return start, true
}

// SyncRecentRawBlocks requests full blocks for the highest maxHeights headers (heights start..tip),
// where start = max(1, tip-maxHeights+1). Height 0 is left to SyncGenesisRawBlock. Best-effort per height.
func SyncRecentRawBlocks(ctx context.Context, w *MsgWriter, p chain.Params, bs *BlockStoreCtx, maxHeights int) {
	if bs == nil || bs.Raw == nil || bs.Journal == nil || maxHeights <= 0 {
		return
	}
	j := bs.Journal
	tip, err := j.TipHeight()
	if err != nil {
		fmt.Fprintf(os.Stderr, "raw blocks batch: tip: %v\n", err)
		return
	}
	if tip < 1 {
		return
	}
	start, ok := tipBackfillRange(tip, maxHeights)
	if !ok {
		return
	}
	applog.Line("block", fmt.Sprintf("raw block tip backfill heights %d..%d (tip=%d)", start, tip, tip))
	for h := start; h <= tip; h++ {
		select {
		case <-ctx.Done():
			return
		default:
		}
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			fmt.Fprintf(os.Stderr, "raw blocks batch: read header %d: %v\n", h, err)
			return
		}
		want := pow.BlockHashLE(h80)
		if err := fetchAndStoreRawBlock(ctx, w, p, want, bs, h); err != nil {
			if isPermanentFetchErr(err) {
				fmt.Fprintf(os.Stderr, "raw blocks batch: peer closed connection at height %d (%v); stopping batch\n", h, err)
				return
			}
			fmt.Fprintf(os.Stderr, "raw blocks batch: height %d: %v\n", h, err)
		}
		if h < tip && rawBlockTipFetchPace > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(rawBlockTipFetchPace):
			}
		}
	}
}

// notifyBlockFromPeer records a delivery for peer bookkeeping (getpeerinfo synced_blocks).
// heightHint is the claim height the batch already requested. Re-deriving it from the block
// id costs a tip->genesis journal scan (a SHA256d per header), which during body IBD means
// millions of hashes per delivered block on the single batch consumer goroutine: that
// backpressured the store workers and the peer read loop and capped IBD at a few blocks/s.
// Only fall back to the scan outside body IBD, where the hash is tip-adjacent and cheap.
func notifyBlockFromPeer(bs *BlockStoreCtx, peerAddr string, want [32]byte, heightHint int64) {
	if bs == nil || bs.OnBlockFromPeer == nil || peerAddr == "" {
		return
	}
	height := heightHint
	if height < 0 && bs.Journal != nil && !BodiesBehindHeaders(bs) {
		if h, err := bs.Journal.HeightByBlockHashLE(want); err == nil {
			height = h
		}
	}
	bs.OnBlockFromPeer(peerAddr, height)
}
