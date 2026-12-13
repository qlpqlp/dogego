// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"dogego/mempool"
	"dogego/wire"
)

// BroadcastFeeFilter sends the current min relay feerate to every connected peer (Core BIP133).
func (pm *PeerMgr) BroadcastFeeFilter(pool *mempool.Pool) {
	if pm == nil || pool == nil {
		return
	}
	body := wire.EncodeFeeFilterPayload(LocalMinRelayFeePerKB(pool))
	pm.mu.Lock()
	writers := make([]*MsgWriter, 0, len(pm.sessions))
	for _, l := range pm.sessions {
		if l.mw != nil {
			writers = append(writers, l.mw)
		}
	}
	pm.mu.Unlock()
	for _, mw := range writers {
		_ = mw.Write("feefilter", body)
	}
}

// BroadcastMempool requests BIP35 mempool inv from connected NODE_BLOOM peers when
// block sync is caught up. Peers without bloom disconnect on "mempool" (Core).
func (pm *PeerMgr) BroadcastMempool() int {
	if pm == nil {
		return 0
	}
	pm.mu.Lock()
	writers := make([]*MsgWriter, 0, len(pm.sessions))
	for _, l := range pm.sessions {
		if l.mw != nil && peerAcceptsMempoolRequest(l.peer) {
			writers = append(writers, l.mw)
		}
	}
	pm.mu.Unlock()
	sent := 0
	for _, mw := range writers {
		if err := mw.Write("mempool", nil); err == nil {
			sent++
		}
	}
	return sent
}
