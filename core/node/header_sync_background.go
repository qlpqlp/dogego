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
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/p2p"
	"dogego/store"
)

const (
	headerSyncBackgroundMaxWait = 5 * time.Minute
	// Core-style: don't let one background pass or one peer candidate monopolize recovery.
	headerSyncRecoveryPassTimeout      = 3 * time.Minute
	headerSyncRecoveryCandidateTimeout = 45 * time.Second
)

// HeaderSyncRecoveryEnv drives automatic header catch-up while the node stays running.
type HeaderSyncRecoveryEnv struct {
	Ctx           context.Context
	Dialer        net.Dialer
	Params        chain.Params
	SubVer        string
	LocalServices uint64
	Journal       *store.HeaderJournal
	Aux           *store.HeaderAuxJournal
	BlockStore    *BlockStoreCtx
	FeeFilters    *FeeFilterSet
	RawBackfill   int
	RawFill       *progressiveRawState
	DiscoveryFeed *PeerDiscoveryFeed
	Discovered    []string
	Scorer        *BlockPeerScorer
	AddrBook      *AddrBook
	AddedNodes    []string
	OnSuccess     func(peer headerSyncPeer)
	// RefreshDiscovery re-runs DNS/fixed-seed discovery when candidates are stale (optional).
	RefreshDiscovery func() []string
	// OnExhausted runs when the recovery loop exits without attaching a peer (optional).
	OnExhausted func(lastErr error)
	// OnLiveTip runs when the local header tip is already current, so the caller
	// can drop the catch-up latch. Leaving it set force-restarts this loop and
	// cancels the live getheaders socket (tip stops moving).
	OnLiveTip func()
}

var headerSyncBGRecoveryRunning atomic.Int32
var headerSyncBGMu sync.Mutex
var headerSyncBGCancel context.CancelFunc
var headerSyncBGRunID uint64
var headerSyncBGActiveConn struct {
	mu   sync.Mutex
	conn net.Conn
}

func setHeaderSyncBGActiveConn(c net.Conn) {
	headerSyncBGActiveConn.mu.Lock()
	headerSyncBGActiveConn.conn = c
	headerSyncBGActiveConn.mu.Unlock()
}

func clearHeaderSyncBGActiveConn() {
	headerSyncBGActiveConn.mu.Lock()
	headerSyncBGActiveConn.conn = nil
	headerSyncBGActiveConn.mu.Unlock()
}

// StartHeaderSyncBackgroundRecovery retries header sync with local journal rewinds until success or ctx cancel.
func StartHeaderSyncBackgroundRecovery(env HeaderSyncRecoveryEnv) {
	StartHeaderSyncBackgroundRecoveryOnce(env)
}

// StartHeaderSyncBackgroundRecoveryOnce starts at most one background recovery goroutine.
func StartHeaderSyncBackgroundRecoveryOnce(env HeaderSyncRecoveryEnv) bool {
	if !headerSyncBGRecoveryRunning.CompareAndSwap(0, 1) {
		return false
	}
	runCtx, cancel := context.WithCancel(env.Ctx)
	headerSyncBGMu.Lock()
	headerSyncBGRunID++
	runID := headerSyncBGRunID
	headerSyncBGCancel = cancel
	headerSyncBGMu.Unlock()
	go func() {
		var lastExit error
		defer func() {
			headerSyncBGMu.Lock()
			if headerSyncBGRunID == runID {
				headerSyncBGCancel = nil
			}
			headerSyncBGMu.Unlock()
			headerSyncBGRecoveryRunning.Store(0)
			if env.OnExhausted != nil {
				env.OnExhausted(lastExit)
			}
		}()
		env.Ctx = runCtx
		lastExit = runHeaderSyncBackgroundRecovery(env)
	}()
	return true
}

// ForceRestartHeaderSyncBackgroundRecovery cancels the currently running background recovery pass.
// Caller should schedule StartHeaderSyncBackgroundRecoveryOnce shortly after this returns true.
func ForceRestartHeaderSyncBackgroundRecovery() bool {
	headerSyncBGMu.Lock()
	cancel := headerSyncBGCancel
	headerSyncBGMu.Unlock()
	if cancel == nil || headerSyncBGRecoveryRunning.Load() == 0 {
		return false
	}
	cancel()
	headerSyncBGActiveConn.mu.Lock()
	if c := headerSyncBGActiveConn.conn; c != nil {
		_ = c.Close()
	}
	headerSyncBGActiveConn.mu.Unlock()
	return true
}

// RestartHeaderSyncBackgroundRecoverySoon cancels a stuck pass (if any) then re-arms recovery,
// retrying Start until the old goroutine has exited. Fixes the race where AfterFunc(2s) fired
// while headerSyncBGRecoveryRunning was still 1, so auto-fix never restarted.
func RestartHeaderSyncBackgroundRecoverySoon(start func() bool) {
	if start == nil {
		return
	}
	_ = ForceRestartHeaderSyncBackgroundRecovery()
	go func() {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if headerSyncBGRecoveryRunning.Load() == 0 {
				if start() {
					return
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
		// Last attempt even if the old flag is wedged-clear is impossible; StartOnce is a no-op then.
		_ = start()
	}()
}

func runHeaderSyncBackgroundRecovery(env HeaderSyncRecoveryEnv) error {
	wait := 200 * time.Millisecond
	if env.Journal == nil || !HeaderTipStaleNow(env.Journal) {
		wait = headerSyncBackgroundInitial
	}
	pass := 0
	var lastSyncErr error
	for {
		select {
		case <-env.Ctx.Done():
			return env.Ctx.Err()
		case <-time.After(wait):
		}
		pass++
		NoteHeaderRecoveryPass(pass, "waiting for peers or retry interval")
		tipBefore := int64(-1)
		if env.Journal != nil {
			tipBefore, _ = env.Journal.TipHeight()
		}
		ok, peer, lastErr := tryHeaderSyncRecoveryPass(env, pass, lastSyncErr)
		tipAfter := tipBefore
		if env.Journal != nil {
			tipAfter, _ = env.Journal.TipHeight()
		}
		madeProgress := tipAfter > tipBefore
		chasing := env.Journal != nil && (HeaderTipStaleNow(env.Journal) || headersBehindPeerTip(env.Journal, currentNetworkHeaderHint()))
		if madeProgress || chasing {
			// Stay on the peers already connected. Backing off into multi-minute
			// sleeps left the tip behind while recovery dialed addresses that never answered.
			wait = 200 * time.Millisecond
		}
		if !ok && peer == nil && lastErr == nil && shouldDeferHeaderRecoveryForBodyIBD(env.BlockStore) {
			applog.Line("headers", "background header recovery stopped while deep body IBD runs (dial budget reserved for block download)")
			return nil
		}
		if !ok && peer == nil && lastErr == nil && headerRecoveryIdleAtLiveTip(env.Journal, env.BlockStore) {
			applog.Line("headers", "background header recovery stopped: header tip is current (mesh sendheaders/getheaders follows the next block)")
			if env.OnLiveTip != nil {
				env.OnLiveTip()
			}
			return nil
		}
		if lastErr != nil {
			lastSyncErr = lastErr
			if shouldAutoRecoverHeaderSync(lastErr) {
				noteHeaderSyncFailure(lastErr)
			}
		}
		if ok && peer != nil && env.OnSuccess != nil {
			env.OnSuccess(*peer)
			return nil
		}
		if lastErr != nil && !shouldAutoRecoverHeaderSync(lastErr) {
			// Candidate/pass deadlines and force-cancel must not permanently stop catch-up
			// while the tip is still millions of headers behind the network.
			if errors.Is(lastErr, context.Canceled) && env.Ctx.Err() != nil {
				return lastErr
			}
			if errors.Is(lastErr, context.DeadlineExceeded) || IsBenignShutdownErr(lastErr) {
				applog.Line("headers", fmt.Sprintf("background header recovery soft-continue after %v (tip %d)", lastErr, tipAfter))
			} else {
				applog.Line("headers", fmt.Sprintf("background header recovery stopped (non-recoverable): %v", lastErr))
				return lastErr
			}
		}
		if !chasing && !madeProgress && wait < headerSyncBackgroundMaxWait {
			wait += 15 * time.Second
			if wait > headerSyncBackgroundMaxWait {
				wait = headerSyncBackgroundMaxWait
			}
		}
	}
}

// liveHeaderFanShouldDial is false while a getheaders just sent to connected
// peers can still move the tip. Dialing new addresses before that reply lands
// is how recovery reported 64 timeouts with 32 peers already connected.
func liveHeaderFanShouldDial(tip int64) bool {
	now := time.Now()
	prevTip := liveHeaderFanTip.Load()
	prevAt := liveHeaderFanAtUnixNano.Load()
	if prevAt == 0 {
		liveHeaderFanTip.Store(tip)
		liveHeaderFanAtUnixNano.Store(now.UnixNano())
		return false
	}
	due := liveHeaderFanDialDue(prevTip, tip, time.Unix(0, prevAt), now)
	// A not-yet-due poll must keep the original timestamp. Recovery calls this
	// every 200ms; rewriting "now" on each call made the 1.5s reply window
	// restart forever, so a frozen tip never opened a dedicated header download.
	if tip > prevTip || due {
		liveHeaderFanTip.Store(tip)
		liveHeaderFanAtUnixNano.Store(now.UnixNano())
	}
	return due
}

func liveHeaderFanDialDue(prevTip, tip int64, prevAt, now time.Time) bool {
	if prevAt.IsZero() || now.Before(prevAt) {
		return false
	}
	if tip > prevTip {
		return false
	}
	return now.Sub(prevAt) >= 1500*time.Millisecond
}

var (
	liveHeaderFanTip        atomic.Int64
	liveHeaderFanAtUnixNano atomic.Int64
)

// headerRecoveryIdleAtLiveTip is true when extra recovery dials would hide the live
// tip instead of finding it. Core/btcd follow the next block from sendheaders+inv
// on existing peers; redialing 12 seeds while nTime is fresh is the stall.
func headerRecoveryIdleAtLiveTip(j *store.HeaderJournal, bs *BlockStoreCtx) bool {
	if j == nil || HeaderTipStaleNow(j) {
		return false
	}
	// A fresh nTime with peers still ahead is not "caught up". Stopping here
	// left getheaders off until the 10-minute stale window (live: mesh ahead,
	// local tip frozen).
	if headersBehindPeerTip(j, currentNetworkHeaderHint()) {
		return false
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	if bs != nil {
		cont := bs.ContiguousRawHeight()
		if cont >= 0 && tip-cont > connectLiveTipTolerance {
			return false
		}
	}
	return true
}

// releaseHeaderCatchUpWhenLive is true when the header-catch-up latch should drop.
// Core idles header sync once no peer is ahead and the tip nTime is inside the
// stale window. A stuck latch force-restarts background recovery on every P2P
// tick; that restart closes the live getheaders link and the tip stops advancing.
func releaseHeaderCatchUpWhenLive(j *store.HeaderJournal, bs *BlockStoreCtx, peerStart int32, nowUnix int64) bool {
	if j == nil || ShouldChaseNetworkHeaderTip(j, peerStart, nowUnix) {
		return false
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	if bs != nil {
		cont := bs.ContiguousRawHeight()
		if cont >= 0 && tip-cont > connectLiveTipTolerance {
			return false
		}
	}
	return true
}

func tryHeaderSyncRecoveryPass(env HeaderSyncRecoveryEnv, pass int, lastSyncErr error) (bool, *headerSyncPeer, error) {
	if env.Journal == nil || env.Ctx == nil {
		return false, nil, nil
	}
	if headerRecoveryIdleAtLiveTip(env.Journal, env.BlockStore) {
		NoteHeaderRecoveryPass(pass, "idle: header tip is current")
		return false, nil, nil
	}
	if pm := currentLivePeerMgr(nil); pm != nil && env.Journal != nil {
		tipNow, _ := env.Journal.TipHeight()
		if sent := pm.RequestHeadersTopUpFromRelays(env.Params, env.Journal, 0); sent > 0 {
			applog.Line("headers", fmt.Sprintf("background header recovery %d: getheaders on %d live peer(s) before redial", pass, sent))
			if !liveHeaderFanShouldDial(tipNow) {
				NoteHeaderRecoveryPass(pass, fmt.Sprintf("getheaders on %d live peer(s)", sent))
				return false, nil, nil
			}
		} else if headersBehindPeerTip(env.Journal, currentNetworkHeaderHint()) || HeaderTipStaleNow(env.Journal) {
			// No live peer can supply new headers (all at or behind tip). Dial now.
			NoteHeaderRecoveryPass(pass, "no live peer ahead of tip - dialing for headers")
		}
	}
	if shouldDeferHeaderRecoveryForBodyIBD(env.BlockStore) {
		tip, _ := env.Journal.TipHeight()
		cont := int64(-1)
		if env.BlockStore != nil {
			cont = env.BlockStore.ContiguousRawHeight()
		}
		NoteHeaderRecoveryPass(pass, fmt.Sprintf("deferred: deep body IBD (headers tip %d, bodies %d)", tip, cont))
		applog.Line("headers", fmt.Sprintf("background header recovery %d deferred (deep body IBD; tip %d cont %d) - preserving dial budget for block download", pass, tip, cont))
		return false, nil, nil
	}
	passCtx, cancelPass := context.WithTimeout(env.Ctx, headerSyncRecoveryPassTimeout)
	defer cancelPass()
	ok, recErr := runLocalHeaderJournalRecovery(env.Journal, env.Aux, env.Params, env.BlockStore, lastSyncErr)
	if recErr != nil {
		return false, nil, recErr
	}
	if ok && env.BlockStore != nil {
		MaybeResetContiguousAfterHeaderRewind(env.BlockStore)
	}
	if ok {
		applog.Line("headers", fmt.Sprintf("background header recovery %d: pruned stale headers/blocks - probing peers", pass))
	}
	discovered := env.Discovered
	if env.RefreshDiscovery != nil && recoveryShouldRefreshDiscovery(pass, -1) {
		if fresh := env.RefreshDiscovery(); len(fresh) > 0 {
			discovered = fresh
			env.Discovered = fresh
		}
	}
	peers := HeaderSyncProbeCandidates(p2p.MergeHostPorts(p2p.ImmediateSeedAddresses(env.Params), DiscoverySnapshot(env.DiscoveryFeed, discovered)), env.Scorer, env.AddedNodes)
	if len(peers) == 0 && env.RefreshDiscovery != nil {
		if fresh := env.RefreshDiscovery(); len(fresh) > 0 {
			discovered = fresh
			env.Discovered = fresh
			peers = HeaderSyncProbeCandidates(p2p.MergeHostPorts(p2p.ImmediateSeedAddresses(env.Params), DiscoverySnapshot(env.DiscoveryFeed, discovered)), env.Scorer, env.AddedNodes)
		}
	}
	if len(peers) == 0 {
		return false, nil, fmt.Errorf("no peer candidates for header recovery")
	}
	probeCtx := passCtx
	var cancelProbe context.CancelFunc
	if pm := currentLivePeerMgr(nil); pm != nil && pm.SessionCount() > 0 {
		// The mesh is already up. A 64-dial sweep of dead addresses must not
		// own recovery for minutes while those peers can still be asked.
		probeCtx, cancelProbe = context.WithTimeout(passCtx, 3*time.Second)
	}
	probed, probeErr := probeHeaderSyncPeers(probeCtx, env.Dialer, peers, env.Params, env.SubVer, env.LocalServices, headerSyncPeerProbeMax, env.Scorer, env.AddrBook)
	if cancelProbe != nil {
		cancelProbe()
	}
	if probeErr != nil {
		return false, nil, probeErr
	}
	if len(probed) == 0 {
		errMsg := "no peers handshook for header recovery"
		if probeErr != nil {
			errMsg = probeErr.Error()
		}
		applog.Line("headers", fmt.Sprintf("background header recovery %d: %s - clear banlist.json if many peers are banned, or set peer=host:port", pass, errMsg))
		return false, nil, fmt.Errorf("%s", errMsg)
	}
	defer func() {
		for _, p := range probed {
			closeHeaderSyncPeer(p)
		}
	}()
	var lastErr error
	for i, peer := range probed {
		applog.Line("headers", fmt.Sprintf("background header sync with %s (candidate %d/%d)", peer.addr, i+1, len(probed)))
		NoteHeaderRecoveryPass(pass, fmt.Sprintf("downloading from %s", peer.addr))
		if peer.conn != nil {
			setHeaderSyncBGActiveConn(peer.conn)
		}
		// Slice DownloadHeaders under a candidate deadline, but keep the same peer while the
		// tip advances. A bare DeadlineExceeded used to abort recovery as "non-recoverable"
		// (IsBenignShutdownErr) even after thousands of headers landed - freezing mid-chain tips.
		peerDone := false
		for !peerDone {
			if err := passCtx.Err(); err != nil {
				clearHeaderSyncBGActiveConn()
				if errors.Is(err, context.DeadlineExceeded) {
					return false, nil, fmt.Errorf("timeout waiting for headers: background recovery pass exceeded %s", headerSyncRecoveryPassTimeout)
				}
				return false, nil, err
			}
			startTip, _ := env.Journal.TipHeight()
			candidateCtx, cancelCandidate := context.WithTimeout(passCtx, headerSyncRecoveryCandidateTimeout)
			// Headers-only on the recovery link: block bodies use block-assist / primary getdata.
			err := DownloadHeaders(candidateCtx, peer.mw, env.Params, env.Journal, env.Aux, env.FeeFilters, env.BlockStore, env.RawBackfill, env.RawFill, peer.startHeight(), env.DiscoveryFeed, true, env.Scorer, env.AddrBook)
			cancelCandidate()
			endTip, _ := env.Journal.TipHeight()
			if err == nil {
				endTip, _ := env.Journal.TipHeight()
				// DownloadHeaders returns nil when THIS peer has nothing more. That is
				// not global catch-up while the tip still trails the network (or tip nTime
				// is stale). Exiting recovery here froze mid-IBD headers (live: tip ~2.7M,
				// peer ~6.3M, recovery gone, only occasional relay bursts).
				netH := int32(0)
				if env.BlockStore != nil {
					netH = env.BlockStore.NetworkHeaderHeight()
				}
				if h := peer.startHeight(); h > netH {
					netH = h
				}
				if headersBehindPeerTip(env.Journal, netH) || HeaderTipStaleNow(env.Journal) {
					applog.Line("headers", fmt.Sprintf("background: peer %s finished getheaders at tip %d but network still ahead (%d) - trying next candidate", peer.addr, endTip, netH))
					lastErr = fmt.Errorf("header sync incomplete at height %d (peer reports %d): connect again or wait for block catch-up before more headers", endTip, netH)
					peerDone = true
					if shouldTryNextHeaderSyncPeer(lastErr) {
						noteHeaderSyncPeerFailure(env.Scorer, env.AddrBook, peer.addr, lastErr)
						break
					}
					clearHeaderSyncBGActiveConn()
					return false, nil, lastErr
				}
				clearHeaderSyncBGActiveConn()
				win := peer
				for j, other := range probed {
					if j != i {
						closeHeaderSyncPeer(other)
					}
				}
				probed[i] = headerSyncPeer{}
				return true, &win, nil
			}
			if endTip > startTip && headerSyncShouldContinueAfterProgress(err) {
				if env.Ctx.Err() != nil {
					clearHeaderSyncBGActiveConn()
					return false, nil, env.Ctx.Err()
				}
				applog.Line("headers", fmt.Sprintf("background: peer %s advanced tip %d→%d; continuing same candidate", peer.addr, startTip, endTip))
				NoteHeaderRecoveryPass(pass, fmt.Sprintf("progress on %s tip %d", peer.addr, endTip))
				continue
			}
			if errors.Is(err, context.DeadlineExceeded) || (err != nil && strings.Contains(err.Error(), "timeout waiting for headers")) {
				err = fmt.Errorf("timeout waiting for headers: background candidate %s made no header progress in %s", peer.addr, headerSyncRecoveryCandidateTimeout)
			}
			lastErr = err
			peerDone = true
			if shouldTryNextHeaderSyncPeer(err) {
				noteHeaderSyncPeerFailure(env.Scorer, env.AddrBook, peer.addr, err)
				if IsHeaderRewindRetryErr(err) && env.BlockStore != nil {
					MaybeResetContiguousAfterHeaderRewind(env.BlockStore)
				}
				applog.Line("headers", fmt.Sprintf("background: peer %s (%v); trying next candidate", peer.addr, err))
				break
			}
			clearHeaderSyncBGActiveConn()
			return false, nil, err
		}
		clearHeaderSyncBGActiveConn()
	}
	if errors.Is(passCtx.Err(), context.DeadlineExceeded) {
		return false, nil, fmt.Errorf("timeout waiting for headers: background recovery pass exceeded %s", headerSyncRecoveryPassTimeout)
	}
	return false, nil, lastErr
}

// headerSyncShouldContinueAfterProgress is true when a timed-out slice still moved the tip.
// Force-restart (context.Canceled) must still stop so RestartSoon can reprobe peers.
func headerSyncShouldContinueAfterProgress(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "timeout waiting for headers") ||
		strings.Contains(s, "header sync stall")
}

func recoveryShouldRefreshDiscovery(pass int, candidateCount int) bool {
	if candidateCount == 0 {
		return true
	}
	return pass == 1 || pass%4 == 0
}
