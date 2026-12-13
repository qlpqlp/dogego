// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"dogego/blockstats"
	"dogego/pools"
)

// blockStatsCacheTTL bounds how often the ring is re-aggregated for the dashboard.
const blockStatsCacheTTL = 5 * time.Second

var (
	blockStatsCacheMu  sync.Mutex
	blockStatsCacheKey string
	blockStatsCacheAt  time.Time
	blockStatsCacheVal []byte
)

// registerBlockStatsRoutes serves GET /api/blockstats (explorer-style daily /
// hourly aggregates, pool shares, transfer bands, recent blocks).
func registerBlockStatsRoutes(mux *http.ServeMux, cfg StartConfig) {
	mux.HandleFunc("/api/blockstats", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		var x *blockstats.Indexer
		if cfg.BlockStats != nil {
			x = cfg.BlockStats()
		}
		if x == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"available": false,
				"note":      "Block statistics start once the full node has stored block bodies.",
			})
			return
		}
		q := r.URL.Query()
		opt := blockstats.Options{}
		if n, err := strconv.Atoi(q.Get("days")); err == nil && n > 0 && n <= 120 {
			opt.Days = n
		}
		if n, err := strconv.Atoi(q.Get("pool_days")); err == nil && n > 0 && n <= 90 {
			opt.PoolDays = n
		}
		if n, err := strconv.Atoi(q.Get("recent")); err == nil && n > 0 && n <= 200 {
			opt.Recent = n
		}
		key := q.Encode()
		blockStatsCacheMu.Lock()
		if blockStatsCacheKey == key && time.Since(blockStatsCacheAt) < blockStatsCacheTTL && blockStatsCacheVal != nil {
			b := blockStatsCacheVal
			blockStatsCacheMu.Unlock()
			_, _ = w.Write(b)
			return
		}
		blockStatsCacheMu.Unlock()
		s := x.Summary(time.Now(), opt)
		out := map[string]any{
			"available": true,
			"summary":   s,
		}
		b, err := json.Marshal(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		blockStatsCacheMu.Lock()
		blockStatsCacheKey, blockStatsCacheAt, blockStatsCacheVal = key, time.Now(), b
		blockStatsCacheMu.Unlock()
		_, _ = w.Write(b)
	})
}

// minedByForPayload attributes a stored block to a pool for BlockStep (reads the
// real coinbase and AuxPoW parent coinbase from the payload).
func minedByForPayload(payload []byte, pubVer, scriptVer byte) map[string]any {
	if len(payload) < 80 {
		return nil
	}
	a := pools.IdentifyPayload(payload, pubVer, scriptVer)
	out := map[string]any{
		"label":      a.Label(),
		"identified": a.Identified(),
		"auxpow":     a.AuxPoW,
	}
	if a.Method != "" {
		out["method"] = a.Method
	}
	if a.Address != "" {
		out["address"] = a.Address
	}
	if a.Tag != "" {
		out["tag"] = strings.TrimSpace(a.Tag)
	}
	if a.CoinbaseText != "" {
		out["coinbase_text"] = a.CoinbaseText
	}
	if a.ParentCoinbaseText != "" {
		out["parent_coinbase_text"] = a.ParentCoinbaseText
	}
	return out
}
