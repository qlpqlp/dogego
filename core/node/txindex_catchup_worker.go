// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"strconv"
	"time"

	"dogego/applog"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// startTxIndexCatchUpWorker indexes deferred tx/addr indexes in the background while body IBD
// keeps Put-path indexing deferred. Yields to in-flight getdata, wallet history catch-up,
// and heavy UTXO connect lag.
func startTxIndexCatchUpWorker(ctx context.Context, bs *BlockStoreCtx, j *store.HeaderJournal, raw *store.RawBlockStore, lastTx *int64, downloadBusy func() bool, walletThrough func() int64) {
	if bs == nil || j == nil || raw == nil || lastTx == nil || bs.TxIndex == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(indexCatchUpTick)
		defer ticker.Stop()
		var lastYieldLog, lastProgressLog time.Time
		// Resume from the persisted watermark (verified against the stored block there) so a
		// restart does not re-read every block from height 0; Core keeps the same "best block
		// indexed" locator for -txindex.
		if *lastTx < 0 {
			if wm := resumeTxIndexWatermark(bs.TxIndex, j, raw); wm >= 0 {
				*lastTx = wm
				SetTxIndexThrough(wm)
				applog.Line("index", "txindex catch-up resumes after height "+strconv.FormatInt(wm, 10))
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				deadline := time.Now().Add(indexCatchUpTickBudget)
				for {
					if reason, lag := indexCatchUpYieldReason(bs, downloadBusy, walletThrough); reason != "" {
						if time.Since(lastYieldLog) >= 10*time.Second {
							msg := "txindex catch-up yield reason=" + reason
							if reason == "connect_lag" || reason == "bodies_behind" {
								msg += " lag=" + strconv.FormatInt(lag, 10)
							}
							applog.Debug("index", msg)
							lastYieldLog = time.Now()
						}
						break
					}
					if !txIndexCatchUpBatch(bs, j, raw, lastTx, &lastProgressLog) || time.Now().After(deadline) || ctx.Err() != nil {
						break
					}
				}
			}
		}
	}()
}

// txIndexCatchUpBatch indexes the next batch of stored blocks after *lastTx and
// reports whether stored blocks remain past the new watermark.
func txIndexCatchUpBatch(bs *BlockStoreCtx, j *store.HeaderJournal, raw *store.RawBlockStore, lastTx *int64, lastLog *time.Time) bool {
	cont := bs.ContiguousRawHeight()
	if cont < 0 {
		return false
	}
	from := *lastTx + 1
	if *lastTx < 0 {
		from = 0
	}
	if cont < from {
		return false
	}
	to := from + indexCatchUpBatchSize - 1
	if to > cont {
		to = cont
	}
	n := indexTxStoredRange(from, to, j, raw)
	*lastTx = to
	SetTxIndexThrough(to)
	_ = bs.TxIndex.SetIndexedThrough(to)
	if n > 0 && (to == cont || time.Since(*lastLog) >= 10*time.Second) {
		applog.Line("index", "txindex catch-up: indexed through height "+strconv.FormatInt(to, 10)+
			" (contiguous "+strconv.FormatInt(cont, 10)+")")
		*lastLog = time.Now()
	}
	return to < cont
}

// resumeTxIndexWatermark returns the persisted catch-up height when the block stored at that
// height is still indexed (coinbase txid lookup), otherwise -1 so the walk restarts at genesis.
func resumeTxIndexWatermark(txIx *store.TxIndex, j *store.HeaderJournal, raw *store.RawBlockStore) int64 {
	if txIx == nil || j == nil || raw == nil {
		return -1
	}
	wm := txIx.IndexedThrough()
	if wm < 0 {
		return -1
	}
	if tip, err := j.TipHeight(); err != nil || wm > tip {
		if err == nil && tip >= 0 {
			wm = tip
		} else {
			return -1
		}
	}
	h80, err := j.ReadHeaderAt(wm)
	if err != nil {
		return -1
	}
	blockRaw, err := raw.Get(pow.BlockHashLE(h80))
	if err != nil || len(blockRaw) < 80 {
		return -1
	}
	tx, _, err := wire.ReadTxAtIndex(blockRaw, 0)
	if err != nil || tx == nil {
		return -1
	}
	if _, err := txIx.LookupHit(store.TxIDIndexFileNameLE(tx.TxHash())); err != nil {
		return -1
	}
	return wm
}

func indexTxStoredRange(from, to int64, j *store.HeaderJournal, raw *store.RawBlockStore) int {
	if j == nil || raw == nil || to < 0 {
		return 0
	}
	if from < 0 {
		from = 0
	}
	n := 0
	for h := from; h <= to; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			return n
		}
		id := pow.BlockHashLE(h80)
		blockRaw, err := raw.Get(id)
		if err != nil || len(blockRaw) < 80 {
			continue
		}
		raw.IndexStoredBlock(id, blockRaw)
		n++
	}
	return n
}
