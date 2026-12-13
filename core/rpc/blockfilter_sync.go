// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"sync"
	"time"

	"dogego/pow"
	"dogego/store"
)

// filterSyncCacheTTL keeps getblockchaininfo off the filter index between polls.
// A linear walk from chainActive used to Stat every missing legacy filter file
// and held the call past a 10s dashboard timeout.
const filterSyncCacheTTL = 30 * time.Second

var filterSyncCache struct {
	mu     sync.Mutex
	asked  int64
	height int64
	at     time.Time
	ok     bool
}

// BlockFilterSyncedHeight returns the highest chainActive height with a stored basic filter, or -1.
// The indexed set is treated as a prefix: filters are written in height order.
// The search uses the database only, so a legacy filters/basic directory cannot stall RPC.
func BlockFilterSyncedHeight(j HeaderJournal, chainHeight int64, f *store.BlockFilterIndex) int64 {
	if j == nil || f == nil || chainHeight < 0 {
		return -1
	}
	filterSyncCache.mu.Lock()
	if filterSyncCache.ok && filterSyncCache.asked == chainHeight && time.Since(filterSyncCache.at) < filterSyncCacheTTL {
		h := filterSyncCache.height
		filterSyncCache.mu.Unlock()
		return h
	}
	filterSyncCache.mu.Unlock()

	if n, err := f.Count(); err == nil && n == 0 {
		filterSyncCache.mu.Lock()
		filterSyncCache.asked = chainHeight
		filterSyncCache.height = -1
		filterSyncCache.at = time.Now()
		filterSyncCache.ok = true
		filterSyncCache.mu.Unlock()
		return -1
	}
	has := func(h int64) bool {
		if h < 0 {
			return false
		}
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			return false
		}
		return f.HasIndexed(pow.BlockHashLE(h80))
	}
	var found int64
	if has(chainHeight) {
		found = chainHeight
	} else {
		lo, hi := int64(-1), chainHeight-1
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			if mid < 0 {
				break
			}
			if has(mid) {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		found = lo
	}
	filterSyncCache.mu.Lock()
	filterSyncCache.asked = chainHeight
	filterSyncCache.height = found
	filterSyncCache.at = time.Now()
	filterSyncCache.ok = true
	filterSyncCache.mu.Unlock()
	return found
}
