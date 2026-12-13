// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "sync"

// utxoConnectMu serializes ConnectBlock replay (catch-up worker, syncutxo RPC, bounded SyncUtxo).
var utxoConnectMu sync.Mutex

func withUtxoConnectLock(fn func() error) error {
	if fn == nil {
		return nil
	}
	utxoConnectMu.Lock()
	defer utxoConnectMu.Unlock()
	return fn()
}

// tryWithUtxoConnectLock runs fn only when no connect replay is in flight.
// ran=false means another pass (catch-up worker, startup pass, syncutxo RPC)
// owns the lock; the caller must not wait for it.
func tryWithUtxoConnectLock(fn func() error) (ran bool, err error) {
	if fn == nil {
		return false, nil
	}
	if !utxoConnectMu.TryLock() {
		return false, nil
	}
	defer utxoConnectMu.Unlock()
	return true, fn()
}

// UtxoConnectInFlight reports whether connect replay holds utxoConnectMu.
func UtxoConnectInFlight() bool {
	ok := utxoConnectMu.TryLock()
	if ok {
		utxoConnectMu.Unlock()
		return false
	}
	return true
}
