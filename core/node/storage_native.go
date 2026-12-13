// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"sync"
	"time"

	"dogego/analytics"
	"dogego/store"
)

type storageSummaryCache struct {
	mu      sync.Mutex
	scanned time.Time
	ttl     time.Duration
	summary map[string]interface{}
}

func (c *storageSummaryCache) get(ttl time.Duration, build func() map[string]interface{}) map[string]interface{} {
	if c == nil {
		return build()
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.summary != nil && time.Since(c.scanned) < c.ttl && c.scanned.After(time.Time{}) {
		out := make(map[string]interface{}, len(c.summary))
		for k, v := range c.summary {
			out[k] = v
		}
		return out
	}
	sm := build()
	c.summary = sm
	c.scanned = time.Now()
	c.ttl = ttl
	out := make(map[string]interface{}, len(sm))
	for k, v := range sm {
		out[k] = v
	}
	return out
}

func nativeStorageSummary(chainRoot string, rbFn func() *store.RawBlockStore, txFn func() *store.TxIndex, contiguousBody func() int64) func() map[string]interface{} {
	var cache storageSummaryCache
	return func() map[string]interface{} {
		rb := (*store.RawBlockStore)(nil)
		txIx := (*store.TxIndex)(nil)
		if rbFn != nil {
			rb = rbFn()
		}
		if txFn != nil {
			txIx = txFn()
		}
		if rb != nil {
			cache.mu.Lock()
			if cache.summary != nil && cache.summary["native_rawblocks"] == nil {
				cache.summary = nil
				cache.scanned = time.Time{}
			}
			cache.mu.Unlock()
		}
		// Heavy dir walks (txindex file counts) compete with body IBD I/O.
		// Live blk*.dat / leftover-bin sizes overlay every call so Chain disk stays current.
		sm := cache.get(5*time.Minute, func() map[string]interface{} {
			out := map[string]interface{}{
				"storage_mode": store.StorageNative,
				"layout":       "native",
			}
			cont := int64(-1)
			if contiguousBody != nil {
				cont = contiguousBody()
			}
			// Bodies still catching headers: never walk txindex / full raw Count / compression
			// stats. The old "cont < 5_050_000" gate flipped off once contiguous passed
			// assumevalid and hung /api/analytics/summary under getdata load.
			deepBodyIBD := cont >= 0 && cont < 6_000_000
			var headersBytes, utxoBytes, txB int64
			if chainRoot != "" {
				out["native_headers"] = filepath.Join(chainRoot, "headers.bin")
				headersBytes += analytics.SubdirSizeIfExists(filepath.Join(chainRoot, "headers"))
				headersBytes += analytics.SubdirSizeIfExists(filepath.Join(chainRoot, "headers.bin"))
				headersBytes += analytics.SubdirSizeIfExists(filepath.Join(chainRoot, "headers_aux.bin"))
				out["headers_bytes"] = headersBytes
				// headers.bin is 80 bytes/header (no aux) - cheap tip estimate for the IBD gate.
				if headersBytes >= 80 {
					estTip := headersBytes/80 - 1
					if cont >= 0 {
						deepBodyIBD = estTip-cont > 10_000
					}
				}
				utxoBytes = analytics.SubdirSizeIfExists(filepath.Join(chainRoot, "utxo.cache"))
				if utxoBytes > 0 {
					out["utxo_bytes"] = utxoBytes
				}
				if !deepBodyIBD {
					_, fullTx, _ := analytics.ChainHeaderIndexBytes(chainRoot)
					txB = fullTx
					out["txindex_bytes"] = txB
				}
			}
			if rb != nil {
				out["native_rawblocks"] = rb.Dir()
				opts := rb.StorageOpts()
				out["block_layout"] = opts.Layout
				out["block_zstd"] = opts.Zstd
				if !deepBodyIBD {
					if n, err := rb.Count(); err == nil {
						out["native_raw_block_count"] = n
					}
				} else if cont >= 0 {
					out["native_raw_block_count"] = int(cont) + 1
				}
				if !deepBodyIBD {
					if cs, err := rb.CachedCompressionStats(45 * time.Second); err == nil && cs.BlockCount > 0 {
						out["blocks_logical_bytes"] = cs.LogicalBytes
						out["blocks_stored_payload_bytes"] = cs.StoredPayloadBytes
						out["compression_ratio"] = cs.CompressionRatio
						out["compression_savings_pct"] = cs.CompressionSavingsPct
					}
				}
			}
			out["native_tx_index"] = txIx != nil
			if txIx != nil && !deepBodyIBD {
				if legacy, v2, err := txIx.FormatStats(); err == nil {
					out["native_txindex_legacy_files"] = legacy
					out["native_txindex_v2_files"] = v2
				}
			}
			if cont >= 0 {
				out["native_contiguous_body_height"] = cont
			}
			if free, total, err := analytics.VolumeUsage(chainRoot); err == nil && total > 0 {
				out["volume_free_bytes"] = int64(free)
				out["volume_total_bytes"] = int64(total)
				usedPct := 100.0 * float64(total-free) / float64(total)
				out["volume_used_percent"] = usedPct
			}
			return out
		})
		overlayLiveRawblocksBytes(sm, rb, chainRoot)
		return sm
	}
}

func overlayLiveRawblocksBytes(sm map[string]interface{}, rb *store.RawBlockStore, chainRoot string) {
	if sm == nil {
		return
	}
	var rawB int64
	approx := false
	if rb != nil {
		if cheap, err := rb.BytesOnDisk(); err == nil {
			rawB = cheap
			if !rb.PayloadBytesReady() {
				approx = true
			}
		}
	} else if chainRoot != "" {
		if n, err := store.SumBundledBlkDatBytes(filepath.Join(chainRoot, "rawblocks")); err == nil {
			rawB = n
			approx = true
		}
	}
	sm["rawblocks_bytes"] = rawB
	headersBytes := anyInt64(sm["headers_bytes"])
	utxoBytes := anyInt64(sm["utxo_bytes"])
	txB := anyInt64(sm["txindex_bytes"])
	sm["chain_bytes_total"] = headersBytes + rawB + utxoBytes + txB
	if approx {
		sm["disk_bytes_approx"] = true
	} else {
		delete(sm, "disk_bytes_approx")
	}
}

func anyInt64(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	default:
		return 0
	}
}
