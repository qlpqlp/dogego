// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"fmt"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/mempressure"
	"dogego/store"
)

// utxoFlushFlight keeps the governor and the heap guard from flushing the
// chainstate at the same time. The flush runs off the caller so a poll or an
// RPC handler is not stuck on the fsync.
var utxoFlushFlight atomic.Bool

// runSingleFlight starts fn once. A second call while fn is still running
// returns false and does not start another copy.
func runSingleFlight(gate *atomic.Bool, fn func()) bool {
	if gate == nil || fn == nil {
		return false
	}
	if !gate.CompareAndSwap(false, true) {
		return false
	}
	go func() {
		defer gate.Store(false)
		fn()
	}()
	return true
}

func flushUtxoSingleFlight(u *store.UtxoCache) bool {
	if u == nil || !u.DiskBacked() || u.ApproxMemoryBytes() < hardFlushMinWorkingSet {
		return false
	}
	return runSingleFlight(&utxoFlushFlight, func() {
		start := time.Now()
		err := u.Flush()
		d := time.Since(start)
		mempressure.NoteFlush(d, err)
		if err != nil {
			applog.Line("mem", "utxo working-set flush: "+err.Error())
			return
		}
		applog.Line("mem", fmt.Sprintf("utxo working-set flush finished in %s", d.Round(time.Millisecond)))
	})
}
