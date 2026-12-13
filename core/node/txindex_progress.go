// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "sync/atomic"

var txIndexThrough atomic.Int64

func init() {
	txIndexThrough.Store(-1)
}

// SetTxIndexThrough records the highest height indexed by the background txindex catch-up worker.
func SetTxIndexThrough(h int64) {
	if h < 0 {
		return
	}
	for {
		cur := txIndexThrough.Load()
		if h <= cur {
			return
		}
		if txIndexThrough.CompareAndSwap(cur, h) {
			return
		}
	}
}

// TxIndexThrough returns the tracked tx index catch-up tip (-1 if unknown).
func TxIndexThrough() int64 {
	return txIndexThrough.Load()
}
