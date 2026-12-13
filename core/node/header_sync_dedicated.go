// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"dogego/applog"
	"dogego/chain"
	"dogego/store"
)

// DedicatedHeaderSyncEnv runs headers-first sync on a dedicated TCP session so the primary
// outbound link can interleave block getdata (Core multiplexes one loop; DogeGo splits links).
type DedicatedHeaderSyncEnv struct {
	Ctx             context.Context
	Params          chain.Params
	Journal         *store.HeaderJournal
	Aux             *store.HeaderAuxJournal
	FeeFilters      *FeeFilterSet
	BlockStore      *BlockStoreCtx
	RawBackfill     int
	RawFill         *progressiveRawState
	DiscoveryFeed   *PeerDiscoveryFeed
	Scorer          *BlockPeerScorer
	AddrBook        *AddrBook
	OnYieldOrDone   func() // optional: header catch-up still needed (after dedicated exits)
	OnCaughtUp      func() // optional: clear catch-up when network headers are caught up
}

var dedicatedHeaderSyncRunning atomic.Int32

var dedicatedHeaderConnMu sync.Mutex
var dedicatedHeaderConn net.Conn
var dedicatedHeaderCancel context.CancelFunc

func setDedicatedHeaderConn(c net.Conn) {
	dedicatedHeaderConnMu.Lock()
	dedicatedHeaderConn = c
	dedicatedHeaderConnMu.Unlock()
}

// InterruptDedicatedHeaderSync closes the dedicated header TCP session so a
// hung ReadMessage cannot own headerCatchUpPending forever.
func InterruptDedicatedHeaderSync() {
	dedicatedHeaderConnMu.Lock()
	c := dedicatedHeaderConn
	cancel := dedicatedHeaderCancel
	dedicatedHeaderConnMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if c != nil {
		_ = c.Close()
	}
}

// StartDedicatedHeaderSync launches DownloadHeaders on peer in the background. At most one
// dedicated header IBD runs at a time; background HeaderSyncRecovery runs only after yield,
// disconnect, or watchdog stall (Core-style single coordinator during normal IBD).
func StartDedicatedHeaderSync(env DedicatedHeaderSyncEnv, peer headerSyncPeer) bool {
	if peer.conn == nil || peer.mw == nil {
		return false
	}
	if env.Journal != nil && HeaderTipStaleNow(env.Journal) {
		tip, _ := env.Journal.TipHeight()
		// Only skip peers that are severely behind the chain (more than ~2 weeks behind).
		// Peers with handshake height near the tip may have new blocks mined since handshake.
		if h := peer.startHeight(); h > 0 && int64(h) < tip-2016 {
			applog.Line("headers", fmt.Sprintf("skip dedicated header sync on %s: handshake height %d is far behind tip %d", peer.addr, h, tip))
			return false
		}
	}
	if !dedicatedHeaderSyncRunning.CompareAndSwap(0, 1) {
		return false
	}
	go func() {
		var kickBackground bool
		headerCtx, cancel := context.WithCancel(env.Ctx)
		setDedicatedHeaderConn(peer.conn)
		dedicatedHeaderConnMu.Lock()
		dedicatedHeaderCancel = cancel
		dedicatedHeaderConnMu.Unlock()
		defer func() {
			cancel()
			dedicatedHeaderConnMu.Lock()
			if dedicatedHeaderCancel != nil {
				dedicatedHeaderCancel = nil
			}
			dedicatedHeaderConnMu.Unlock()
			setDedicatedHeaderConn(nil)
			dedicatedHeaderSyncRunning.Store(0)
			if kickBackground && env.OnYieldOrDone != nil {
				env.OnYieldOrDone()
			}
		}()
		addr := peer.addr
		startH := peer.startHeight()
		resetDedicatedEmptyHeadersPoll()
		applog.Line("headers", fmt.Sprintf("dedicated header sync on %s (start height %d) - primary link free for block bodies", addr, startH))
		NoteDedicatedHeaderSync(addr, fmt.Sprintf("start height %d", startH))
		if env.BlockStore != nil && startH > 0 {
			env.BlockStore.NotePeerStartHeight(startH)
		}
		if env.Journal != nil {
			env.Journal.ReconcileCountCacheFromDisk()
		}
		if env.BlockStore != nil {
			env.BlockStore.SetNetworkTimeSource(nil, peer.dv)
		}
		err := DownloadHeaders(headerCtx, peer.mw, env.Params, env.Journal, env.Aux, env.FeeFilters, env.BlockStore, env.RawBackfill, env.RawFill, startH, env.DiscoveryFeed, true, env.Scorer, env.AddrBook)
		tip, _ := env.Journal.TipHeight()
		stillBehind := headersBehindPeerTip(env.Journal, startH)
		if err != nil {
			noteHeaderSyncPeerFailure(env.Scorer, env.AddrBook, addr, err)
			NoteDedicatedHeaderSyncDone(addr, err)
			interrupted := IsBenignShutdownErr(err) && (env.Ctx == nil || env.Ctx.Err() == nil)
			if interrupted {
				applog.Line("headers", fmt.Sprintf("dedicated header sync on %s interrupted (%v); rotating while node stays up", addr, err))
			} else if isHeaderSyncYieldForBackground(err) {
				applog.Line("headers", fmt.Sprintf("dedicated header sync yielded on %s (%v)", addr, err))
			} else if shouldAutoRecoverHeaderSync(err) {
				noteHeaderSyncFailure(err)
				applog.Line("headers", fmt.Sprintf("dedicated header sync on %s ended (%v); background header sync will retry", addr, err))
			} else {
				applog.Line("headers", fmt.Sprintf("dedicated header sync on %s failed: %v", addr, err))
			}
			if stillBehind || interrupted || HeaderTipStaleNow(env.Journal) || outstandingUnknownAnnounced() {
				kickBackground = true
			}
			closeHeaderSyncPeer(peer)
			return
		}
		NoteDedicatedHeaderSyncDone(addr, nil)
		applog.Line("headers", fmt.Sprintf("dedicated header sync on %s finished at tip %d (peer height %d)", addr, tip, startH))
		if stillBehind {
			applog.Line("headers", fmt.Sprintf("header tip %d still behind network (peer %s height %d) - background header sync continues", tip, addr, startH))
			kickBackground = true
		} else if env.OnCaughtUp != nil {
			env.OnCaughtUp()
		}
		closeHeaderSyncPeer(peer)
	}()
	return true
}
