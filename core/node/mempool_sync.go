// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/mempool"
)

// mempoolSyncState requests peer mempool inventory once after block download catches up (BIP35 / Core).
type mempoolSyncState struct {
	mu             sync.Mutex
	sent           bool
	lastUnconnPrune time.Time
}

func (s *mempoolSyncState) reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.sent = false
	s.mu.Unlock()
}

// onSleepResume drops the pre-sleep pool and asks peers again.
// Txs mined into blocks while the machine was asleep are still in the local
// pool until those bodies are stored. Peer mempools no longer list them, so
// the count disagrees with the network until BIP35 runs. Clearing now and
// resetting the request latch makes the next tip-follow tick refill from
// live peers instead of waiting out the 90s retry.
func (s *mempoolSyncState) onSleepResume(bs *BlockStoreCtx, pool *mempool.Pool, orphans *mempool.OrphanPool) {
	if s == nil {
		return
	}
	s.reset()
	s.mu.Lock()
	s.lastUnconnPrune = time.Time{}
	s.mu.Unlock()
	pruned := 0
	n := 0
	if pool != nil && pool.Paused() {
		// Operator paused the pool. Do not wipe it. Still drop txs already
		// sitting in stored bodies ahead of chainActive.
		pruned = pruneMempoolAgainstUnconnectedBodies(bs, pool)
	} else if pool != nil {
		n = pool.Clear()
	}
	o := 0
	if orphans != nil && (pool == nil || !pool.Paused()) {
		o = orphans.Clear()
	}
	if n > 0 || o > 0 || pruned > 0 {
		applog.Line("mempool", fmt.Sprintf("sleep resume: cleared %d mempool tx(s) and %d orphan(s); pruned %d stored block(s) still ahead of chainActive", n, o, pruned))
	}
}

const mempoolSyncRetry = 90 * time.Second
const mempoolUnconnectedPruneInterval = 10 * time.Second

func (s *mempoolSyncState) maybePruneUnconnected(bs *BlockStoreCtx, pool *mempool.Pool, orphans *mempool.OrphanPool) {
	if s == nil || bs == nil {
		return
	}
	poolEmpty := pool == nil || pool.Count() == 0
	orphanEmpty := orphans == nil || orphans.Count() == 0
	if poolEmpty && orphanEmpty {
		return
	}
	s.mu.Lock()
	due := s.lastUnconnPrune.IsZero() || time.Since(s.lastUnconnPrune) >= mempoolUnconnectedPruneInterval
	if due {
		s.lastUnconnPrune = time.Now()
	}
	s.mu.Unlock()
	if !due {
		return
	}
	pruneMempoolAgainstUnconnectedBodies(bs, pool)
	if n := dropMempoolTxsAlreadyInChain(bs, pool, orphans); n > 0 {
		s.reset()
		applog.Line("mempool", fmt.Sprintf("removed %d mempool/orphan tx(s) already mined or spent on chain", n))
	}
}

func (s *mempoolSyncState) maybeRequest(ctx context.Context, mw *MsgWriter, p chain.Params, bs *BlockStoreCtx, raw *progressiveRawState, pm *PeerMgr, pool *mempool.Pool, orphans *mempool.OrphanPool) {
	if s == nil || mw == nil || bs == nil {
		return
	}
	_ = p
	_ = raw
	if ShouldSuppressInvTxFetchDuringIBD(bs) {
		// Drop a pool built against an old UTXO set. The next catch-up exit asks peers again.
		s.reset()
		discardMempoolWhileChainLags(pool, orphans)
		return
	}
	mempoolLagCleared.Store(false)
	// Bodies between chainActive and contiguous tip already contain many "mempool"
	// txs. Prune those before BIP35 dump so size matches explorers/Core at tip.
	s.maybePruneUnconnected(bs, pool, orphans)
	s.mu.Lock()
	if s.sent {
		s.mu.Unlock()
		return
	}
	s.sent = true
	s.mu.Unlock()

	select {
	case <-ctx.Done():
		s.mu.Lock()
		s.sent = false
		s.mu.Unlock()
		return
	default:
	}
	sent := 0
	if pm != nil && !peerAcceptsMempoolRequest(pm.primaryVersion()) {
		// Core drops peers that send "mempool" when it runs without NODE_BLOOM.
		applog.Line("mempool", "primary peer does not advertise NODE_BLOOM; skipping BIP35 mempool request on it")
	} else if err := mw.Write("mempool", nil); err != nil {
		// The primary socket is quiet or gone; the relay mesh is asked anyway so
		// the mempool still fills from any healthy peer.
		applog.Line("mempool", "mempool request to primary peer: "+err.Error())
	} else {
		sent++
		applog.Line("mempool", "requested primary peer mempool (BIP35)")
	}
	if pm != nil {
		if n := pm.BroadcastMempool(); n > 0 {
			sent += n
			applog.Line("mempool", "requested mempool from relay peers (BIP35)")
		}
	}
	if sent == 0 {
		s.mu.Lock()
		s.sent = false
		s.mu.Unlock()
		return
	}
	retry := mempoolSyncRetry
	if pool != nil && pool.Count() < 32 {
		// Empty/thin pool after IBD: ask bloom peers again soon. Non-bloom
		// peers still fill via inv/tx; BIP35 is the only snapshot dump.
		retry = 15 * time.Second
	}
	go func() {
		t := time.NewTimer(retry)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reset()
		}
	}()
}

// mempoolLagCleared remembers that this catch-up already dropped the stale pool,
// so the quiet path does not clear a pool the operator paused on purpose later.
var mempoolLagCleared atomic.Bool

// discardMempoolWhileChainLags drops txs accepted against a chainActive that is
// still far behind the header tip. Those entries are not the live network mempool.
func discardMempoolWhileChainLags(pool *mempool.Pool, orphans *mempool.OrphanPool) {
	if !mempoolLagCleared.CompareAndSwap(false, true) {
		return
	}
	n := 0
	if pool != nil && !pool.Paused() {
		n = pool.Clear()
	}
	o := 0
	if orphans != nil {
		o = orphans.Clear()
	}
	if n > 0 || o > 0 {
		applog.Line("mempool", "cleared stale mempool (chainActive is behind the header tip, so those txs were not the live network pool)")
	}
}
