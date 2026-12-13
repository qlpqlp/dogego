// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"sync"
	"time"

	"dogego/store"
	"dogego/wire"
)

var ErrDeepHeaderSyncOwned = errors.New("deep header sync already has an active owner")

var deepHeaderOwner struct {
	sync.Mutex
	peer string
}

// acquireDeepHeaderSyncOwner enforces btcd/ltcd's single active historical
// header stream. Other peers remain connected as hot standbys and may still
// announce new tips, but they do not race duplicate 2000-header windows.
func acquireDeepHeaderSyncOwner(peer string) (func(), error) {
	deepHeaderOwner.Lock()
	if deepHeaderOwner.peer != "" {
		deepHeaderOwner.Unlock()
		return nil, ErrDeepHeaderSyncOwned
	}
	deepHeaderOwner.peer = peer
	deepHeaderOwner.Unlock()
	return func() {
		deepHeaderOwner.Lock()
		if deepHeaderOwner.peer == peer {
			deepHeaderOwner.peer = ""
		}
		deepHeaderOwner.Unlock()
	}, nil
}

func deepHeaderSyncOwned() bool {
	deepHeaderOwner.Lock()
	owned := deepHeaderOwner.peer != ""
	deepHeaderOwner.Unlock()
	return owned
}

func headerRequestAnchorMoved(j *store.HeaderJournal, req *HeaderRequestContext) bool {
	if j == nil || req == nil {
		return false
	}
	tip, err := j.TipHeight()
	if err != nil {
		return false
	}
	if tip != req.AnchorHeight {
		return true
	}
	hash, err := j.LastTipHash()
	return err == nil && hash != req.AnchorHash
}

// headerSyncMadeProgressLocked reports a real header append inside within.
// Caller must hold syncActivity.mu. Do not call RecentHeaderSyncProgress from
// that section: the mutex is not reentrant, and that nested lock froze the
// node loop, header recovery, and block getdata (live: tip stuck ~3.38M while
// peers were at ~6.39M).
func headerSyncMadeProgressLocked(now time.Time, within time.Duration) bool {
	lastAt := syncActivity.lastProgressAt
	lastKind := syncActivity.lastKind
	if lastAt.IsZero() {
		return false
	}
	// Only real header appends count. Dedicated start/stop and recovery chatter must
	// not look like progress or the watchdog sits forever while the tip is frozen.
	if lastKind != "headers" {
		return false
	}
	return now.Sub(lastAt) < within
}

// RecentHeaderSyncProgress reports whether headers advanced recently (NoteHeadersAppended / dedicated).
func RecentHeaderSyncProgress(within time.Duration) bool {
	syncActivity.mu.Lock()
	ok := headerSyncMadeProgressLocked(time.Now(), within)
	syncActivity.mu.Unlock()
	return ok
}

// headerSyncDeferProgressWindow is how fresh a dedicated header append must be before
// background recovery yields. Short so a slow single link cannot block multi-peer catch-up.
const headerSyncDeferProgressWindow = 8 * time.Second

// ShouldDeferBackgroundHeaderSync is true while the dedicated header peer is running and
// making fresh progress. When the dedicated link stalls, recovery (and parallel assist)
// must be allowed to race getheaders.
func ShouldDeferBackgroundHeaderSync() bool {
	if dedicatedHeaderSyncRunning.Load() == 0 {
		return false
	}
	if !RecentHeaderSyncProgress(headerSyncDeferProgressWindow) {
		return false
	}
	return true
}

// NetworkPeerStartHeight returns the highest plausible start height on connected peers.
func NetworkPeerStartHeight(handshake *wire.DecodedVersion, peerMgr *PeerMgr) int32 {
	var hs []int32
	if handshake != nil && handshake.StartHeight > 0 {
		hs = append(hs, handshake.StartHeight)
	}
	if peerMgr != nil {
		hs = append(hs, peerMgr.PeerStartHeights()...)
	}
	return robustMaxStartHeight(hs)
}

// BestAdvertisedPeerHeight merges handshake/session heights with every height already
// recorded on the block store (assist/relay version messages). Handshake nStartingHeight
// alone goes stale while mining needs the best known network tip.
func BestAdvertisedPeerHeight(handshake *wire.DecodedVersion, peerMgr *PeerMgr, bs *BlockStoreCtx) int32 {
	h := NetworkPeerStartHeight(handshake, peerMgr)
	if bs == nil {
		return h
	}
	return robustMaxStartHeight([]int32{h, bs.NetworkHeaderHeight()})
}
