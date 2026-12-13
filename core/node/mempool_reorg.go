// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"fmt"

	"dogego/applog"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// Caps for CollectDisconnectedTxRaws so deep rewinds cannot OOM the process.
const (
	maxDisconnectedResurrectTxs   = 10_000
	maxDisconnectedResurrectBytes = 50 << 20 // ~50 MiB of serialized tx bytes
)

// CollectDisconnectedTxRaws gathers non-coinbase transaction raw bytes from stored
// bodies at heights (fromHeight+1)..tipHeight inclusive (keepThrough+1 .. tip).
//
// Order matches Core DisconnectTipBlock: tip-down by height, then reverse non-coinbase
// order within each block (children before parents; orphan promote resolves).
// Missing or unreadable bodies are skipped. Collection stops at maxDisconnectedResurrectTxs
// or maxDisconnectedResurrectBytes.
func CollectDisconnectedTxRaws(j *store.HeaderJournal, raw *store.RawBlockStore, fromHeight, tipHeight int64) [][]byte {
	if j == nil || raw == nil || tipHeight <= fromHeight {
		return nil
	}
	var out [][]byte
	var totalBytes int
	for h := tipHeight; h > fromHeight; h-- {
		h80, err := j.ReadHeaderAt(h)
		if err != nil || len(h80) < 80 {
			continue
		}
		id := pow.BlockHashLE(h80[:80])
		body, err := raw.Get(id)
		if err != nil || len(body) == 0 {
			continue
		}
		var nonCB [][]byte
		_ = wire.ForEachBlockTx(body, func(txIndex uint32, tx *wire.Tx) error {
			if txIndex == 0 || consensus.IsCoinbaseTx(tx) {
				return nil
			}
			ser, err := tx.Serialize()
			if err != nil || len(ser) == 0 {
				return nil
			}
			nonCB = append(nonCB, ser)
			return nil
		})
		for i := len(nonCB) - 1; i >= 0; i-- {
			ser := nonCB[i]
			if len(out) >= maxDisconnectedResurrectTxs {
				return out
			}
			if totalBytes+len(ser) > maxDisconnectedResurrectBytes {
				return out
			}
			out = append(out, ser)
			totalBytes += len(ser)
		}
	}
	return out
}

// ResurrectDisconnectedMempoolTxs re-admits disconnected transaction raws into the mempool
// (Core-style resurrection after reorg / truncate). Callers should pass raws from
// CollectDisconnectedTxRaws (tip-down, reverse within block).
//
// For each raw: skip if already in pool; otherwise call admit. ErrOrphanTx counts as
// accepted (stored pending parents). Other admit errors count as skipped.
// orphans is unused here (admit closes over the orphan pool) but kept for call-site clarity.
func ResurrectDisconnectedMempoolTxs(pool *mempool.Pool, orphans *mempool.OrphanPool, raws [][]byte, admit func(raw []byte) error) (accepted, skipped int) {
	_ = orphans
	if admit == nil {
		return 0, len(raws)
	}
	for _, raw := range raws {
		tx, err := wire.DeserializeTx(raw)
		if err != nil {
			skipped++
			continue
		}
		if consensus.IsCoinbaseTx(tx) {
			skipped++
			continue
		}
		id := mempool.TxIDDisplayHex(tx.TxHash())
		if pool != nil && pool.ContainsTxID(id) {
			skipped++
			continue
		}
		err = admit(raw)
		if err != nil {
			if errors.Is(err, consensus.ErrOrphanTx) {
				accepted++
				continue
			}
			skipped++
			continue
		}
		accepted++
	}
	applog.Line("mempool", fmt.Sprintf("reorg resurrect: accepted %d skipped %d", accepted, skipped))
	return accepted, skipped
}
