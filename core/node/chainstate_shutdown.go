// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/store"
)

// Chainstate durability at shutdown.
//
// Observed live: with the chainstate flush registered as the last defer, every
// earlier flush step could spend its own 12 s budget and the process was
// force-exited after 25 s, so the UTXO working set (up to 15 minutes of
// ConnectBlock work) was simply dropped on most restarts. The connect worker
// also kept replaying blocks during shutdown, so even when the flush ran it was
// racing new dirty coins.
//
// Fix: shutdown first raises connectStopRequested so replay loops stop at the
// next block, then flushes the chainstate immediately (in parallel with the
// other defers) under its own, larger budget. The force-exit timer waits for
// that flush before killing the process.

// ChainstateShutdownFlushBudget bounds the final chainstate flush. Flushing a
// few million dirty coins to Pebble on a slow disk can take well over a minute.
const ChainstateShutdownFlushBudget = 3 * time.Minute

// RestartReplacementWait is how long a dashboard replacement waits for the
// process it is replacing. A live flush took longer than 3 minutes. The old
// 90 second wait let the new process exit while the old one still held the
// datadir lock, and mainnet stayed stopped.
const RestartReplacementWait = GracefulShutdownBudget + ForceExitAfterGrace + ChainstateShutdownFlushBudget + 3*time.Minute

// connectStopRequested is set when shutdown begins; ConnectBlock replay loops
// check it between blocks and return so the chainstate flush can start.
var connectStopRequested atomic.Bool

// RequestConnectStop asks all connect replay loops to finish at the next block.
func RequestConnectStop() { connectStopRequested.Store(true) }

// ConnectStopRequested reports whether shutdown asked replay loops to stop.
func ConnectStopRequested() bool { return connectStopRequested.Load() }

// resetConnectStopForTests clears the flag (tests only).
func resetConnectStopForTests() { connectStopRequested.Store(false) }

// chainstateShutdownFlush tracks the one final flush so the Close defer and the
// force-exit timer can wait for it.
var chainstateShutdownFlush struct {
	mu     sync.Mutex
	active atomic.Bool
	done   chan struct{}
}

// chainstateShutdownFlushRunner is created per Run and executes the flush once,
// whether triggered by ctx cancellation or by Run returning.
type chainstateShutdownFlushRunner struct {
	once      sync.Once
	done      chan struct{}
	bsFn      func() *BlockStoreCtx
	utxo      *store.UtxoCache
	chainRoot string
}

// newChainstateShutdownFlush prepares the final flush. bsFn is read when the
// flush fires because the block store is wired up later in Run.
func newChainstateShutdownFlush(bsFn func() *BlockStoreCtx, utxo *store.UtxoCache, chainRoot string) *chainstateShutdownFlushRunner {
	r := &chainstateShutdownFlushRunner{done: make(chan struct{}), bsFn: bsFn, utxo: utxo, chainRoot: chainRoot}
	chainstateShutdownFlush.mu.Lock()
	chainstateShutdownFlush.done = r.done
	chainstateShutdownFlush.mu.Unlock()
	return r
}

// run performs the flush exactly once and closes done afterwards.
func (r *chainstateShutdownFlushRunner) run() {
	r.once.Do(func() {
		defer close(r.done)
		if r.utxo == nil || r.utxo.TipHeight() < 0 {
			return
		}
		chainstateShutdownFlush.active.Store(true)
		defer chainstateShutdownFlush.active.Store(false)
		RequestConnectStop()
		start := time.Now()
		var bs *BlockStoreCtx
		if r.bsFn != nil {
			bs = r.bsFn()
		}
		var err error
		// Taking the connect lock waits for the in-flight ConnectBlock chunk to end
		// (loops honour connectStopRequested) and keeps new replay out while flushing.
		_ = withUtxoConnectLock(func() error {
			if r.utxo.DiskBacked() {
				err = r.utxo.Flush()
				if err == nil {
					saveChainActiveManifestFor(bs, r.utxo, r.chainRoot)
				}
			} else {
				err = PersistUtxoSnapshotIfAligned(bs, r.utxo, store.UtxoSnapshotPath(r.chainRoot), "shutdown")
			}
			return nil
		})
		if err != nil {
			applog.Line("utxo", "shutdown chainstate flush: "+err.Error())
			return
		}
		applog.Line("utxo", "shutdown chainstate flush complete through height "+strconv.FormatInt(r.utxo.TipHeight(), 10)+
			" in "+time.Since(start).Round(100*time.Millisecond).String())
	})
}

// wait blocks until the flush finished or d elapsed; returns false on timeout.
func (r *chainstateShutdownFlushRunner) wait(d time.Duration) bool {
	select {
	case <-r.done:
		return true
	default:
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-r.done:
		return true
	case <-t.C:
		return false
	}
}

// WaitForChainstateShutdownFlush is used by the force-exit timer: while the
// final chainstate flush is running, hold the process alive up to d.
func WaitForChainstateShutdownFlush(d time.Duration) {
	chainstateShutdownFlush.mu.Lock()
	done := chainstateShutdownFlush.done
	chainstateShutdownFlush.mu.Unlock()
	if done == nil {
		return
	}
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	select {
	case <-done:
	case <-deadline.C:
	}
}
