// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"

	"dogego/applog"
	"dogego/chain"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

const (
	maxInvTxFetchPerMessage = 500
	maxInvTxScanPerMessage  = 5000
)

// TxInvMempoolCtx groups dependencies for admitting txs fetched via inv/getdata.
type TxInvMempoolCtx struct {
	Network                chain.Network
	AllowUnverifiedMempool bool
	FullRBF                bool
	Standard               consensus.StandardPolicy
	MempoolLimits          consensus.MempoolRelayLimits
}

// HandleInvTxFetch requests unknown transactions advertised by inv (Core inv→getdata→tx).
// Sends an asynchronous getdata request and lets the normal P2P "tx" message handler admit the transactions.
func HandleInvTxFetch(ctx context.Context, w *MsgWriter, p chain.Params, pool *mempool.Pool, orphans *mempool.OrphanPool, txIx *store.TxIndex, raw *store.RawBlockStore, j consensus.HeaderChain, peerFeeFilter uint64, mc TxInvMempoolCtx, peerAddr string, mb *MisbehaviorTracker, pm *PeerMgr, invPayload []byte) {
	if w == nil || pool == nil || mc.AllowUnverifiedMempool {
		return
	}
	// Each unknown inv does a txindex lookup and then a getdata. During deep
	// chainstate replay that random read evicts the UTXO cache the next block
	// needs. A missing-coin repair is not that: it can run for hours at the tip,
	// and gating on it left the mempool empty while peers relayed normally.
	if chainstateConnectOwnsDisk.Load() {
		return
	}
	entries, err := wire.DecodeInvPayload(invPayload)
	if err != nil || len(entries) == 0 {
		return
	}
	var toFetch []wire.InvEntry
	scanned := 0
	for _, e := range entries {
		// Every entry costs a mempool + txindex lookup; ignore the tail of a huge inv.
		if scanned >= maxInvTxScanPerMessage {
			break
		}
		scanned++
		if e.Type == wire.InvTypeWitnessTx {
			if mb != nil && peerAddr != "" {
				mb.Note(peerAddr, misbehaviorWitnessTx, "witness tx inv")
			}
			applog.Line("mempool", fmt.Sprintf("inv witness tx ignored from %s", peerAddr))
			continue
		}
		if e.Type != wire.InvTypeTx {
			continue
		}
		id := pow.LEUint256DisplayHex(e.Hash[:])
		if pool.ContainsTxID(id) {
			continue
		}
		if txIx != nil {
			if _, _, err := txIx.Lookup(id); err == nil {
				continue
			}
		}
		if orphans != nil && orphans.Contains(id) {
			continue
		}
		toFetch = append(toFetch, e)
		if len(toFetch) >= 5000 {
			break
		}
	}
	if len(toFetch) == 0 {
		return
	}
	totalRequested := 0
	for i := 0; i < len(toFetch); i += maxInvTxFetchPerMessage {
		end := i + maxInvTxFetchPerMessage
		if end > len(toFetch) {
			end = len(toFetch)
		}
		chunk := toFetch[i:end]
		pl, err := wire.EncodeGetData(chunk)
		if err != nil {
			break
		}
		if err := w.Write("getdata", pl); err != nil {
			applog.Line("mempool", fmt.Sprintf("getdata tx request failed to %s: %v", peerAddr, err))
			if pm != nil && isPermanentFetchErr(err) {
				pm.FailPeerLink(peerAddr)
			}
			break
		}
		totalRequested += len(chunk)
	}
	if totalRequested > 0 {
		applog.Debug("mempool", fmt.Sprintf("requested %d tx(s) from %s via getdata", totalRequested, peerAddr))
	}
}
