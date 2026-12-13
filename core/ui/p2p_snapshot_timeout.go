// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"sync"
	"sync/atomic"
	"time"
)

const p2pSnapshotTimeout = 5 * time.Second

// Single-flight P2P snapshots: at most one cfg.P2PSnapshot runs. Timeouts return nil
// without starting another snapshot (orphaned lock-holders previously stacked under IBD
// and collapsed both WebUI latency and claimBatch throughput).
var (
	p2pSnapRunning atomic.Bool
	p2pSnapMu      sync.Mutex
	p2pSnapWait    []chan map[string]any
)

// p2PSnapshotWithTimeout runs cfg.P2PSnapshot on a goroutine and returns nil on timeout.
// During heavy IBD the full P2P snapshot can block on locks; the dashboard still renders journal/contiguous fields.
func p2PSnapshotWithTimeout(fn func() map[string]any) map[string]any {
	return p2PSnapshotWithTimeoutDur(fn, p2pSnapshotTimeout)
}

func p2PSnapshotWithTimeoutDur(fn func() map[string]any, d time.Duration) map[string]any {
	if fn == nil {
		return nil
	}
	if d <= 0 {
		d = p2pSnapshotTimeout
	}

	waitCh := make(chan map[string]any, 1)
	started := false
	p2pSnapMu.Lock()
	if p2pSnapRunning.Load() {
		p2pSnapWait = append(p2pSnapWait, waitCh)
		p2pSnapMu.Unlock()
	} else {
		p2pSnapRunning.Store(true)
		started = true
		p2pSnapMu.Unlock()
		go func() {
			var out map[string]any
			defer func() {
				p2pSnapMu.Lock()
				waiters := p2pSnapWait
				p2pSnapWait = nil
				p2pSnapRunning.Store(false)
				p2pSnapMu.Unlock()
				// Each receiver gets its own top-level map: callers delete and add
				// keys on the result, and one shared map crashed NUCBOX with
				// "concurrent map iteration and map write" in storeP2PSnapshotCache.
				for _, w := range waiters {
					select {
					case w <- cloneP2PSnap(out):
					default:
					}
				}
				select {
				case waitCh <- cloneP2PSnap(out):
				default:
				}
			}()
			out = fn()
		}()
	}

	select {
	case s := <-waitCh:
		return s
	case <-time.After(d):
		if started {
			// Starter timed out: result still delivered to waiters when fn finishes.
			// Do not start another fn - that was the IBD lock pile-up.
		}
		return nil
	}
}

func cloneP2PSnap(s map[string]any) map[string]any {
	if s == nil {
		return nil
	}
	cp := make(map[string]any, len(s)+4)
	for k, v := range s {
		cp[k] = v
	}
	return cp
}
