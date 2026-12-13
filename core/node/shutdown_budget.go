// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
)

// GracefulShutdownBudget is how long defers may flush before the process is force-exited.
const GracefulShutdownBudget = 20 * time.Second

// ForceExitAfterGrace is a small cushion after the flush budget before os.Exit.
const ForceExitAfterGrace = 5 * time.Second

// ShutdownFlushBudget caps individual flush steps (UTXO snapshot, mempool, etc.).
const ShutdownFlushBudget = 12 * time.Second

// intentionalStopClearDir is set when the node is ready so operator Stop() clears the unclean marker
// even if os.Exit skips defers (force-exit after the graceful budget).
var intentionalStopClearDir atomic.Value // string

// mempoolPersistOnStop saves the mempool before os.Exit. A force-exit skips defers,
// which used to drop unconfirmed wallet transactions on every dashboard stop.
var mempoolPersistOnStop atomic.Value // func()

// rpcCookieOnStop is the .cookie path to delete on operator Stop. The file is the
// live RPC password until the process exits.
var rpcCookieOnStop atomic.Value // string

// RegisterMempoolPersist installs the shutdown save. Stop calls it directly because
// os.Exit does not run defers.
func RegisterMempoolPersist(fn func()) {
	if fn == nil {
		return
	}
	mempoolPersistOnStop.Store(fn)
}

func persistMempoolOnStop() {
	fn, _ := mempoolPersistOnStop.Load().(func())
	if fn == nil {
		return
	}
	fn()
}

// RegisterRPCCookieRemoval remembers the .cookie file Stop should delete.
func RegisterRPCCookieRemoval(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	rpcCookieOnStop.Store(path)
}

func removeRPCCookieOnStop() {
	p, _ := rpcCookieOnStop.Load().(string)
	if p == "" {
		return
	}
	_ = os.Remove(p)
}

// RegisterIntentionalStopClearDir records the chain data dir whose unclean-shutdown marker should be
// removed when the operator requests Stop (dashboard / tray / update apply).
func RegisterIntentionalStopClearDir(chainDir string) {
	chainDir = strings.TrimSpace(chainDir)
	if chainDir == "" {
		return
	}
	intentionalStopClearDir.Store(chainDir)
}

func clearIntentionalStopMarker() {
	v, ok := intentionalStopClearDir.Load().(string)
	if !ok || v == "" {
		return
	}
	ClearUncleanShutdown(v)
}

// WrapStopWithForceExit returns a Stop callback that cancels ctx once and force-exits
// if the process is still alive after GracefulShutdownBudget + ForceExitAfterGrace.
// Intentional Stop clears the unclean-shutdown marker so the next start does not run a
// synchronous hour-long repair after a dashboard/tray shutdown.
func WrapStopWithForceExit(cancel func()) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			applog.NoteShutdown("stop requested (tray, restart/update, or node exit)")
			clearIntentionalStopMarker()
			// Save while the pool is still intact. The force-exit below skips defers.
			persistMempoolOnStop()
			removeRPCCookieOnStop()
			fmt.Fprintln(os.Stderr, "DogeGo: shutting down (graceful budget "+GracefulShutdownBudget.String()+")…")
			if cancel != nil {
				cancel()
			}
			go func() {
				time.Sleep(GracefulShutdownBudget + ForceExitAfterGrace)
				// Never kill the process while the chainstate flush is still writing:
				// that drops minutes of validated ConnectBlock work on every restart.
				WaitForChainstateShutdownFlush(ChainstateShutdownFlushBudget)
				fmt.Fprintln(os.Stderr, "DogeGo: graceful shutdown timed out; forcing process exit")
				// os.Exit skips defers; clear again so force-exit after Stop is not treated as a crash.
				clearIntentionalStopMarker()
				persistMempoolOnStop()
				removeRPCCookieOnStop()
				os.Exit(1)
			}()
		})
	}
}

// RunWithTimeout runs fn and returns false if it does not finish within d.
func RunWithTimeout(d time.Duration, fn func()) bool {
	if fn == nil {
		return true
	}
	if d <= 0 {
		fn()
		return true
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}
