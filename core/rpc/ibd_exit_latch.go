// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import "sync/atomic"

// MempoolTipSlackBlocks is how far chainActive may sit behind the header tip before
// the mempool is the live network pool. Core stays in initial block download until
// the active chain tip is within -maxtipage. Dogecoin's target spacing is one minute,
// so 2016 blocks is a little over a day.
const MempoolTipSlackBlocks int64 = 2016

// WalletSpendTipSlackBlocks is how far the connected chain may trail the header tip
// while the wallet still spends. Core's wallet has no sync gate at all: it spends the
// coins it knows and the network judges the transaction. Here the only hold is the
// same initial-block-download boundary the mempool uses, so a slow peer, a missing
// inbound port or a tip race of a few dozen blocks leaves send and receive working.
const WalletSpendTipSlackBlocks = MempoolTipSlackBlocks

// ibdExitLatch mirrors Core IsInitialBlockDownload's latchToFalse: once the node leaves IBD it
// stays out of IBD until process restart (even if tip age or chain work later regress).
// It must be set only after chainActive itself is current. Block files catching the
// header tip is not that moment.
var ibdExitLatch atomic.Bool

// ResetIBDExitLatchForTests clears the latch (tests only).
func ResetIBDExitLatchForTests() {
	ibdExitLatch.Store(false)
}

// ResetIBDExitLatch clears the Core-style IBD latch after a chain rewind so RPC reflects catch-up again.
func ResetIBDExitLatch() {
	ibdExitLatch.Store(false)
}

// IsIBDExitLatched reports whether the node has exited IBD at least once this process run.
func IsIBDExitLatched() bool {
	return ibdExitLatch.Load()
}

// SetIBDExitLatched explicitly records that initial sync / tip was reached.
func SetIBDExitLatched(v bool) {
	ibdExitLatch.Store(v)
}

func applyIBDExitLatch(ibd bool) bool {
	if ibdExitLatch.Load() {
		return false
	}
	if !ibd {
		ibdExitLatch.Store(true)
	}
	return ibd
}
