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
)

// indexCatchUpBatchSize caps filter/tx index work per tick so getdata/header IO stays ahead.
const indexCatchUpBatchSize = 32

// indexCatchUpTick is the idle poll interval when the download path is quiet.
const indexCatchUpTick = 500 * time.Millisecond

// indexCatchUpTickBudget bounds back-to-back batches per tick once nothing asks the
// worker to yield, so an idle node at the tip walks history at disk speed.
const indexCatchUpTickBudget = 2 * time.Second

// secondaryIndexDownloadBusy reports block download work that index catch-up must
// yield to. At the header tip the in-flight set holds the next relay block, which
// stays there until a peer announces it, so it only counts while bodies trail headers.
func secondaryIndexDownloadBusy(bs *BlockStoreCtx, inFlight func() bool) bool {
	if ShouldFreezeSecondaryWorkDuringBodyIBD(bs) {
		return true
	}
	return inFlight != nil && BodiesBehindHeaders(bs) && inFlight()
}

// indexCatchUpYieldReason is the shared yield policy for txindex and filter workers.
// Wallet history over stored bodies runs first (Core/btcd/ltcd order); full-node indexes wait.
func indexCatchUpYieldReason(bs *BlockStoreCtx, downloadBusy func() bool, walletThrough func() int64) (reason string, lag int64) {
	// Any missing body at the header tip owns the disk. The deep-IBD freeze only
	// starts after a 1,024-block gap, so a near-tip hole used to keep the
	// historical txindex (from height 0) running and the live blocks fell behind.
	if bs != nil && BodiesBehindHeaders(bs) {
		gap := int64(0)
		cont := bs.ContiguousRawHeight()
		if bs.Journal != nil {
			if tip, err := bs.Journal.TipHeight(); err == nil && tip >= 0 && cont >= 0 && tip > cont {
				gap = tip - cont
			}
		}
		return "bodies_behind", gap
	}
	if downloadBusy != nil && downloadBusy() {
		return "download_busy", 0
	}
	cont := int64(-1)
	if bs != nil {
		// Same height the wallet catch-up uses (EffectiveContiguous), not SoftSeed
		// claiming the header tip. Otherwise indexes wait on a gap the wallet
		// already considers finished.
		cont = bs.EffectiveContiguousForIBD(-1)
		if cont < 0 {
			cont = bs.ContiguousRawHeight()
		}
	}
	if ShouldDeferSecondaryIndexUntilWallet(walletThrough, cont) {
		return "wallet_first", 0
	}
	if bs != nil && bs.Utxo != nil {
		// Any stored-body gap owns the disk. Indexing in parallel put the live
		// tip back to about one block a minute.
		if n := ConnectCatchUpLag(bs, bs.Utxo); n > 1 {
			return "connect_lag", n
		}
	}
	return "", 0
}

// resumeFilterIndexWatermark returns the persisted filter catch-up height when the filter for
// the block at that height is still stored, otherwise -1 (restart from genesis).
func resumeFilterIndexWatermark(filters *store.BlockFilterIndex, j *store.HeaderJournal) int64 {
	if filters == nil || j == nil {
		return -1
	}
	wm := filters.IndexedThrough()
	if wm < 0 {
		return -1
	}
	if tip, err := j.TipHeight(); err != nil || tip < 0 {
		return -1
	} else if wm > tip {
		wm = tip
	}
	h80, err := j.ReadHeaderAt(wm)
	if err != nil {
		return -1
	}
	if !filters.Has(pow.BlockHashLE(h80)) {
		return -1
	}
	return wm
}

// startBlockFilterCatchUpWorker indexes deferred BIP158 filters in the background.
// It yields while block download is in-flight, the local wallet is still catching up,
// or UTXO connect lag is high so IBD write bandwidth stays on getdata / wallet / connect.
func startBlockFilterCatchUpWorker(ctx context.Context, bs *BlockStoreCtx, j *store.HeaderJournal, raw *store.RawBlockStore, filters *store.BlockFilterIndex, txIx *store.TxIndex, lastFilter *int64, downloadBusy func() bool, walletThrough func() int64) {
	if bs == nil || j == nil || raw == nil || filters == nil || txIx == nil || lastFilter == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(indexCatchUpTick)
		defer ticker.Stop()
		var lastYieldLog time.Time
		// Resume from the persisted watermark when the filter at that height is still stored.
		if *lastFilter < 0 {
			if wm := resumeFilterIndexWatermark(filters, j); wm >= 0 {
				*lastFilter = wm
				SetFilterIndexThrough(wm)
				applog.Line("index", "filter catch-up resumes after height "+strconv.FormatInt(wm, 10))
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if reason, lag := indexCatchUpYieldReason(bs, downloadBusy, walletThrough); reason != "" {
					if time.Since(lastYieldLog) >= 10*time.Second {
						msg := "filter catch-up yield reason=" + reason
						if reason == "connect_lag" || reason == "bodies_behind" {
							msg += " lag=" + strconv.FormatInt(lag, 10)
						}
						applog.Debug("index", msg)
						lastYieldLog = time.Now()
					}
					continue
				}
				cont := bs.ContiguousRawHeight()
				if cont < 0 {
					continue
				}
				last := *lastFilter
				from := last + 1
				if last < 0 {
					from = 0
				}
				if cont < from {
					continue
				}
				to := from + indexCatchUpBatchSize - 1
				if to > cont {
					to = cont
				}
				// Filters hash every spent prevout script, which only the tx index can
				// supply. Past its watermark each block fails and leaves a hole.
				if txThrough := txIx.IndexedThrough(); to > txThrough {
					to = txThrough
				}
				if to < from {
					continue
				}
				indexBlockFiltersRange(from, to, j, raw, filters, txIx)
				*lastFilter = to
				SetFilterIndexThrough(to)
				_ = filters.SetIndexedThrough(to)
				if to-from+1 >= indexCatchUpBatchSize || to%256 == 0 {
					applog.Line("index", "filter catch-up: indexed heights "+strconv.FormatInt(from, 10)+
						"…"+strconv.FormatInt(to, 10)+" (contiguous "+strconv.FormatInt(cont, 10)+")")
				}
			}
		}
	}()
}
