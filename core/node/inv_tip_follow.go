// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/clock"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// Core: unknown block inv → getheaders (headers-first tip follow). Rate-limit so IBD
// getdata is not starved by announcement chatter.
const invTipFollowMinInterval = 50 * time.Millisecond

// lastUnknownAnnouncedHash is Core CNodeState.hashLastUnknownBlock: the newest
// inv/sendheaders hash we do not yet have. getheaders uses it as hashStop so the
// peer is asked for the path to that specific tip, not an open-ended 2000 window.
var lastUnknownAnnouncedHash atomic.Value // [32]byte
var lastUnknownAnnouncedAtUnixNano atomic.Int64

// unknownAnnouncedHashTTL drops a hashStop that never landed. A stale inv hash
// makes every empty getheaders look like failure and hides the real next block.
const unknownAnnouncedHashTTL = 90 * time.Second

// HeaderTipFollowPollInterval is how often a live peer is asked getheaders so mining
// sees new blocks immediately. Handshake height is a snapshot; body IBD must not
// stretch this back to minutes.
func HeaderTipFollowPollInterval() time.Duration {
	return headerTopUpNearTip
}

// ShouldPollHeadersOnLivePeer is true when this connection should send getheaders.
// btcd/ltcd feed headers+inv from every peer into SyncManager even while a sync
// peer is active. MemeTracker does sendheaders+getheaders on every session and
// never treats an empty headers list as globally caught. Dedicated header sync
// must not silence the rest of the mesh (live stall: dedicated running, primary
// stopped polling, tip frozen until recovery).
func ShouldPollHeadersOnLivePeer(dedicatedHeaderRunning bool) bool {
	_ = dedicatedHeaderRunning
	return true
}

// PollLivePeerGetHeaders writes getheaders and returns. Replies are applied on the
// existing read loop (do not steal the primary with a blocking TopUpHeadersRound).
func PollLivePeerGetHeaders(w *MsgWriter, j *store.HeaderJournal, p chain.Params) error {
	if w == nil || j == nil {
		return nil
	}
	payload, err := encodeTopUpGetHeaders(j, p)
	if err != nil {
		return err
	}
	err = RequestHeadersTopUp(w, payload)
	now := time.Now().UnixNano()
	if HeaderTipStaleNow(j) {
		last := lastHeaderMeshPollUnixNano.Load()
		if now-last >= int64(headerTipMeshPollInterval) && lastHeaderMeshPollUnixNano.CompareAndSwap(last, now) {
			if pm := currentLivePeerMgr(nil); pm != nil {
				_ = pm.RequestHeadersTopUpFromRelays(p, j, 0)
			}
		}
		return err
	}
	// Fresh tip: still poll a few relays in parallel on a slower cadence so the
	// first peer to see the next block answers, not only the primary. One
	// getheaders is ~1 KB and an empty reply when nothing is new.
	if tip, terr := j.TipHeight(); terr == nil && !deepHeaderCatchUp(tip) {
		last := lastHeaderParallelPollUnixNano.Load()
		if now-last >= int64(headerTipParallelPollInterval) && lastHeaderParallelPollUnixNano.CompareAndSwap(last, now) {
			if pm := currentLivePeerMgr(nil); pm != nil {
				// Handshake heights stay frozen, so a 4-peer poll can sit on
				// nodes that do not have the next block while another peer does.
				// Once the tip is a block-and-a-half old, ask the whole mesh.
				// This does not drop sockets or restart header sync.
				fan := headerTipParallelPollPeers
				if headerTipAgeSec(j, tip) >= 90 {
					meshLast := lastHeaderMeshPollUnixNano.Load()
					if now-meshLast >= int64(headerTipMeshPollInterval) && lastHeaderMeshPollUnixNano.CompareAndSwap(meshLast, now) {
						fan = maxRelayHeaderTopUpPeers
					}
				}
				_ = pm.RequestHeadersTopUpFromRelays(p, j, fan)
			}
		}
	}
	return err
}

// headerTipAgeSec is how long the local header tip's own nTime has sat versus wall clock.
func headerTipAgeSec(j *store.HeaderJournal, tip int64) int64 {
	t := headerTipBlockTimeUnix(j, tip)
	if t <= 0 {
		return 0
	}
	now := clock.UnixNow()
	if now <= t {
		return 0
	}
	return now - t
}

// headerTipParallelPollInterval is how often, with a fresh header tip, getheaders
// is fanned to several relays besides the primary. Dogecoin blocks are ~1/min; a
// 2s multi-peer poll bounds the lag when the primary is slow to relay.
const headerTipParallelPollInterval = 2 * time.Second

// headerTipParallelPollPeers is how many relays share that parallel poll.
const headerTipParallelPollPeers = 4

var lastHeaderParallelPollUnixNano atomic.Int64

// headerTipMeshPollInterval bounds polls of the whole mesh (16-32 relays). Run
// on the 250ms primary cadence, a stale or 90s-old tip sent ~16 getheaders/s
// that peers answer with empty headers; new blocks still arrive via inv and
// sendheaders, which fan out on their own.
const headerTipMeshPollInterval = 10 * time.Second

var lastHeaderMeshPollUnixNano atomic.Int64

var lastInvTipFollowUnixNano atomic.Int64

// invTipFollowPerPeer is the last getheaders we sent to each peer for an unknown
// inv. A single node-wide 500ms slot dropped every inv except the first, so the
// peer that actually had the new tip was never asked.
var invTipFollowPerPeer sync.Map // peer address → unix nano

var lastHeaderFanUnixNano atomic.Int64

func resetInvTipFollowPeers() {
	invTipFollowPerPeer.Range(func(k, _ any) bool {
		invTipFollowPerPeer.Delete(k)
		return true
	})
	lastHeaderFanUnixNano.Store(0)
	lastHeaderParallelPollUnixNano.Store(0)
	lastHeaderMeshPollUnixNano.Store(0)
}

func peerTipFollowAllowed(addr string, min time.Duration) bool {
	if addr == "" {
		addr = "_"
	}
	now := time.Now().UnixNano()
	if v, ok := invTipFollowPerPeer.Load(addr); ok {
		if last, ok := v.(int64); ok && now-last < int64(min) {
			return false
		}
	}
	invTipFollowPerPeer.Store(addr, now)
	return true
}

func lastUnknownBlockInvHash(j *store.HeaderJournal, invPayload []byte) ([32]byte, bool) {
	if j == nil || len(invPayload) == 0 {
		return [32]byte{}, false
	}
	entries, err := wire.DecodeInvPayload(invPayload)
	if err != nil || len(entries) == 0 {
		return [32]byte{}, false
	}
	var last [32]byte
	found := false
	for _, e := range entries {
		switch e.Type {
		case wire.InvTypeBlock, wire.InvTypeWitnessBlock:
		default:
			continue
		}
		if j.HasHeaderHashNearTip(e.Hash, 2*store.HeaderSegmentSize) {
			continue
		}
		last = e.Hash
		found = true
	}
	return last, found
}

func invHasUnknownBlockHeader(j *store.HeaderJournal, invPayload []byte) bool {
	_, ok := lastUnknownBlockInvHash(j, invPayload)
	return ok
}

func lastHeaderHashFromHeadersPayload(pl []byte) ([32]byte, bool) {
	decoded, err := wire.DecodeHeadersPayload(pl)
	if err != nil || len(decoded) == 0 {
		return [32]byte{}, false
	}
	h80 := decoded[len(decoded)-1].Header80
	if len(h80) != 80 {
		return [32]byte{}, false
	}
	return pow.BlockHashLE(h80), true
}

func noteUnknownAnnouncedHash(h [32]byte) {
	var z [32]byte
	if h == z {
		return
	}
	lastUnknownAnnouncedHash.Store(h)
	lastUnknownAnnouncedAtUnixNano.Store(time.Now().UnixNano())
}

func clearUnknownAnnouncedHash() {
	var z [32]byte
	lastUnknownAnnouncedHash.Store(z)
}

// lastDedicatedEmptyPollUnixNano is when dedicated getheaders last got an empty
// list at the local tip. Watchdog uses this as liveness so empty polls are not
// treated as a frozen journal.
var lastDedicatedEmptyPollUnixNano atomic.Int64

func resetDedicatedEmptyHeadersPoll() {
	lastDedicatedEmptyPollUnixNano.Store(0)
}

func noteDedicatedEmptyHeadersPoll() {
	lastDedicatedEmptyPollUnixNano.Store(time.Now().UnixNano())
}

func recentDedicatedEmptyHeadersPoll(within time.Duration) bool {
	n := lastDedicatedEmptyPollUnixNano.Load()
	if n == 0 || within <= 0 {
		return false
	}
	return time.Since(time.Unix(0, n)) < within
}

// getheadersHashStopForPeer is hashLastUnknownBlock unless this TCP session
// already got an empty headers list for that stop hash. Empty means this peer
// cannot serve it; other peers still need the global announced hash.
func getheadersHashStopForPeer(announced [32]byte, skipUnserved bool) [32]byte {
	if skipUnserved {
		return [32]byte{}
	}
	return announced
}

// announcedTipHashStop is Core hashLastUnknownBlock used as getheaders hashStop.
func announcedTipHashStop(j *store.HeaderJournal) [32]byte {
	v := lastUnknownAnnouncedHash.Load()
	if v == nil {
		return [32]byte{}
	}
	h, ok := v.([32]byte)
	if !ok {
		return [32]byte{}
	}
	var z [32]byte
	if h == z {
		return z
	}
	if j != nil && j.HasHeaderHashNearTip(h, 2*store.HeaderSegmentSize) {
		lastUnknownAnnouncedHash.Store(z)
		return z
	}
	return h
}

func announcedHashLog(h [32]byte) string {
	return hex.EncodeToString(h[:8])
}

// outstandingUnknownAnnounced is true while Core hashLastUnknownBlock is set.
// Handshake nStartingHeight matching the local tip must not hide an inv of a
// block we still need (live: dedicated sat on inv while watchdog thought we were caught up).
func outstandingUnknownAnnounced() bool {
	v := lastUnknownAnnouncedHash.Load()
	if v == nil {
		return false
	}
	h, ok := v.([32]byte)
	if !ok {
		return false
	}
	var z [32]byte
	if h == z {
		return false
	}
	at := lastUnknownAnnouncedAtUnixNano.Load()
	if at > 0 && time.Since(time.Unix(0, at)) > unknownAnnouncedHashTTL {
		clearUnknownAnnouncedHash()
		return false
	}
	return true
}

func sendTipFollowGetHeaders(w *MsgWriter, j *store.HeaderJournal, p chain.Params, hashStop [32]byte, reason string) bool {
	if w == nil || j == nil {
		return false
	}
	addr := w.PeerAddr
	if !peerTipFollowAllowed(addr, invTipFollowMinInterval) {
		return false
	}
	tip, _ := j.TipHeight()
	if deepHeaderCatchUp(tip) {
		// Mid-IBD: tip-continuation only (btcd/ltcd). A full exponential locator lets
		// peers rematch far behind the tip and resend already-stored windows while the
		// deep owner holds exclusive getheaders. hashStop stays the announced hash
		// (Core GETHEADERS(locator, inv.hash)).
		lastInvTipFollowUnixNano.Store(time.Now().UnixNano())
		payload, err := encodeGetHeadersTipContinuationToward(j, p, hashStop)
		if err != nil {
			return false
		}
		if err := RequestHeadersTopUp(w, payload); err != nil {
			applog.Line("headers", "tip-follow getheaders: "+err.Error())
			return false
		}
		applog.Line("headers", reason+" (tip-continuation)")
		return true
	}
	lastInvTipFollowUnixNano.Store(time.Now().UnixNano())
	payload, err := encodeGetHeadersToward(j, p, hashStop)
	if err != nil {
		return false
	}
	if err := RequestHeadersTopUp(w, payload); err != nil {
		applog.Line("headers", "tip-follow getheaders: "+err.Error())
		return false
	}
	applog.Line("headers", reason)
	return true
}

// FanTipGetHeaders asks other connected peers for the path to hashStop.
// The announcing peer is handled by MaybeTipFollowGetHeadersFromInv. One inv
// must not leave the rest of the mesh on a stale locator.
func FanTipGetHeaders(pm *PeerMgr, prefer *MsgWriter, j *store.HeaderJournal, p chain.Params, hashStop [32]byte) int {
	pm = currentLivePeerMgr(pm)
	if pm == nil || j == nil {
		return 0
	}
	tip, _ := j.TipHeight()
	if deepHeaderCatchUp(tip) {
		// Mid-IBD: open-ended multi-peer getheaders, not a single announced hashStop.
		return pm.RequestHeadersTopUpFromRelays(p, j, maxRelayHeaderTopUpPeers)
	}
	var z [32]byte
	if hashStop == z {
		return 0
	}
	now := time.Now().UnixNano()
	last := lastHeaderFanUnixNano.Load()
	if now-last < int64(invTipFollowMinInterval) {
		return 0
	}
	if !lastHeaderFanUnixNano.CompareAndSwap(last, now) {
		return 0
	}
	payload, err := encodeGetHeadersToward(j, p, hashStop)
	if err != nil {
		lastHeaderFanUnixNano.Store(0)
		return 0
	}
	preferAddr := ""
	if prefer != nil {
		preferAddr = prefer.PeerAddr
	}
	type target struct {
		addr string
		w    *MsgWriter
	}
	var targets []target
	add := func(w *MsgWriter) {
		if w == nil || w.PeerAddr == "" || w.PeerAddr == preferAddr {
			return
		}
		for _, t := range targets {
			if t.addr == w.PeerAddr {
				return
			}
		}
		targets = append(targets, target{addr: w.PeerAddr, w: w})
	}
	add(pm.PrimaryWriter())
	for _, addr := range pm.RelayAddrsOrdered(maxRelayHeaderTopUpPeers) {
		add(pm.LinkByAddr(addr))
	}
	sent := 0
	for _, t := range targets {
		if sent >= maxRelayHeaderTopUpPeers {
			break
		}
		if !peerTipFollowAllowed(t.addr, invTipFollowMinInterval) {
			continue
		}
		if err := RequestHeadersTopUp(t.w, payload); err != nil {
			applog.Line("headers", fmt.Sprintf("tip-follow getheaders %s: %v", t.addr, err))
			continue
		}
		sent++
	}
	if sent > 0 {
		applog.Line("headers", fmt.Sprintf("tip-follow getheaders to %d peer(s) hashStop=%s", sent, announcedHashLog(hashStop)))
	}
	return sent
}

// followInvTip is the inv path btcd's blockHandler and Core's net_processing
// share: an unknown block hash is getheaders (to the announcer and to other
// peers, so the tallest tip wins), and any near-tip body gap is getdata to
// several peers in the same turn.
func followInvTip(pm *PeerMgr, w *MsgWriter, j *store.HeaderJournal, p chain.Params, bs *BlockStoreCtx, raw *progressiveRawState, pl []byte) {
	if j != nil && w != nil {
		MarkPeerAheadFromUnknownInv(pm, bs, w.PeerAddr, j, pl)
		if hash, ok := lastUnknownBlockInvHash(j, pl); ok {
			noteUnknownAnnouncedHash(hash)
			MaybeTipFollowGetHeadersFromInv(w, j, p, pl)
			FanTipGetHeaders(pm, w, j, p, hash)
		}
	}
	if raw != nil && bs != nil {
		raw.raceNextBodies(bs, pm, w)
	}
}

// MarkPeerAheadFromUnknownInv bumps the live advertised height when inv names a
// block hash we do not have a header for. Handshake nStartingHeight stays frozen
// after sleep; without this the node idles "caught up to peer height".
func MarkPeerAheadFromUnknownInv(pm *PeerMgr, bs *BlockStoreCtx, addr string, j *store.HeaderJournal, invPayload []byte) bool {
	if !invHasUnknownBlockHeader(j, invPayload) {
		return false
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		tip = 0
	}
	ahead := tip + 1
	if pm != nil && addr != "" {
		pm.NotePeerHeaders(addr, ahead, "")
	}
	if bs != nil && ahead > 0 && ahead <= int64(^uint32(0)>>1) {
		bs.NotePeerStartHeight(int32(ahead))
	}
	return true
}

// MaybeTipFollowGetHeadersFromInv sends getheaders when inv advertises a block hash
// we do not yet have a header for. Core net_processing: GETHEADERS(locator from
// pindexBestHeader, hashStop=inv.hash) so that peer must answer with the path to
// the announced tip. Handshake nStartingHeight is not used.
func MaybeTipFollowGetHeadersFromInv(w *MsgWriter, j *store.HeaderJournal, p chain.Params, invPayload []byte) bool {
	hash, ok := lastUnknownBlockInvHash(j, invPayload)
	if !ok {
		return false
	}
	if w == nil {
		return false
	}
	noteUnknownAnnouncedHash(hash)
	return sendTipFollowGetHeaders(w, j, p, hash,
		"inv tip-follow: unknown block inv → getheaders hashStop="+announcedHashLog(hash))
}

// MaybeTipFollowGetHeadersToward is Core sendheaders handling: a 1-header
// announcement whose prev is not on our chain → GETHEADERS(locator, announced.hash).
func MaybeTipFollowGetHeadersToward(w *MsgWriter, j *store.HeaderJournal, p chain.Params, hashStop [32]byte) bool {
	var z [32]byte
	if hashStop == z || j == nil {
		return false
	}
	if j.HasHeaderHashNearTip(hashStop, 2*store.HeaderSegmentSize) {
		return false
	}
	noteUnknownAnnouncedHash(hashStop)
	return sendTipFollowGetHeaders(w, j, p, hashStop,
		"sendheaders orphan → getheaders hashStop="+announcedHashLog(hashStop))
}

// ContinueGetHeadersAfterInbound is true when Core would send another getheaders
// on this same connection after a headers reply.
func ContinueGetHeadersAfterInbound(n int, partialBatch bool, applyErr error) (towardAnnounced bool, pollTip bool) {
	if applyErr != nil {
		return IsOrphanHeaderAnnouncement(applyErr), false
	}
	if n == 0 && ShouldRetryGetHeadersAfterKnownWindow(partialBatch) {
		return false, true
	}
	if n >= 2000 && !partialBatch {
		return false, true
	}
	return false, false
}

// MaybeContinueGetHeadersAfterInbound asks the same peer for the next header window
// (already-known 2000 or a full 2000 batch) or for the path to an unconnected
// sendheaders announcement.
func MaybeContinueGetHeadersAfterInbound(w *MsgWriter, j *store.HeaderJournal, p chain.Params, pl []byte, n int, partial bool, applyErr error) bool {
	toward, poll := ContinueGetHeadersAfterInbound(n, partial, applyErr)
	if toward {
		hash, ok := lastHeaderHashFromHeadersPayload(pl)
		if !ok {
			return false
		}
		return MaybeTipFollowGetHeadersToward(w, j, p, hash)
	}
	if poll {
		if err := PollLivePeerGetHeaders(w, j, p); err != nil {
			applog.Line("headers", "continue getheaders: "+err.Error())
			return false
		}
		// One peer walking already-stored 2000-windows is too slow / fragile mid-IBD.
		// Fan open-ended getheaders across the mesh so a single closed socket cannot
		// freeze the tip (live: already-stored → continue fail → plateau until watchdog).
		if tip, _ := j.TipHeight(); deepHeaderCatchUp(tip) {
			if pm := currentLivePeerMgr(nil); pm != nil {
				_ = pm.RequestHeadersTopUpFromRelays(p, j, maxRelayHeaderTopUpPeers)
			}
		}
		return true
	}
	return false
}
