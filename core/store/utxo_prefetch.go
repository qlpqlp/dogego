// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"runtime"
	"sort"
	"sync"
)

// PrefetchOutpoints resolves prevouts for one block before ConnectBlock walks it.
// In-memory coins are copied under one read lock. Historical coins are read from
// the chainstate with several Pebble gets at once. A single-threaded Get per input
// left ConnectBlock waiting on disk for most of each block.
// Results are not inserted into the working set, so read-throughs cannot push a
// flush that drops the outputs this catch-up just created.
func (u *UtxoCache) PrefetchOutpoints(keys [][36]byte) map[[36]byte]UtxoEntry {
	return u.prefetchOutpoints(keys)
}

// PrefetchOutpointMeta is the assumevalid prefetch. It still returns the script:
// Pebble reads the whole record either way, and staged coins must be exact disk
// images so a spend can tombstone them without a second read at flush time.
// Script-less staging made every flush undo re-read each spent coin under u.mu.
func (u *UtxoCache) PrefetchOutpointMeta(keys [][36]byte) map[[36]byte]UtxoEntry {
	return u.prefetchOutpoints(keys)
}

func (u *UtxoCache) prefetchOutpoints(keys [][36]byte) map[[36]byte]UtxoEntry {
	if u == nil || len(keys) == 0 {
		return nil
	}
	uniq := make([][36]byte, 0, len(keys))
	seen := make(map[[36]byte]struct{}, len(keys))
	for _, k := range keys {
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		uniq = append(uniq, k)
	}
	out := make(map[[36]byte]UtxoEntry, len(uniq))
	var miss [][36]byte
	u.mu.RLock()
	db := u.db
	for _, k := range uniq {
		c, ok := u.coins[k]
		if ok && !c.spent() {
			out[k] = u.entryLocked(k, &c)
			continue
		}
		if !ok && db != nil {
			miss = append(miss, k)
		}
	}
	u.mu.RUnlock()
	utxoReadStats.lookups.Add(int64(len(uniq)))
	utxoReadStats.memHits.Add(int64(len(out)))
	if db != nil {
		defer maybeLogUtxoReadStats(db)
	}
	if len(miss) == 0 || db == nil {
		return out
	}
	workers := runtime.GOMAXPROCS(0)
	// These gets block on disk, so a small GOMAXPROCS must not serialize them.
	// A catch-up window is thousands of historical misses.
	if len(miss) >= 32 && workers < 32 {
		workers = 32
	}
	if workers > 32 {
		workers = 32
	}
	if workers < 1 {
		workers = 1
	}
	if workers > len(miss) {
		workers = len(miss)
	}
	// Two or more misses are worth overlapping. A single miss stays inline.
	if len(miss) < 2 {
		workers = 1
	}
	// Key order: outputs of one tx share a key prefix and usually an sstable
	// block, so sorted reads hit Pebble's block cache instead of the disk.
	sort.Slice(miss, func(i, j int) bool { return bytes.Compare(miss[i][:], miss[j][:]) < 0 })
	var mu sync.Mutex
	var wg sync.WaitGroup
	ch := make(chan [36]byte, len(miss))
	for _, k := range miss {
		ch <- k
	}
	close(ch)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]struct {
				k [36]byte
				e UtxoEntry
			}, 0, 8)
			for k := range ch {
				e, found, err := db.get(k)
				if err != nil || !found {
					continue
				}
				local = append(local, struct {
					k [36]byte
					e UtxoEntry
				}{k, e})
			}
			if len(local) == 0 {
				return
			}
			mu.Lock()
			for _, it := range local {
				out[it.k] = it.e
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// stagePrefetchedLocked copies parallel chainstate hits into the working set as
// clean coins. Caller holds u.mu. Coins already cached are left alone so a dirty
// output from an earlier block in this catch-up is not replaced by a stale read.
func (u *UtxoCache) stagePrefetchedLocked(entries map[[36]byte]UtxoEntry) {
	if u == nil || len(entries) == 0 {
		return
	}
	if u.coins == nil {
		u.coins = make(map[[36]byte]utxoCoin, len(entries))
	}
	for k, e := range entries {
		if _, ok := u.coins[k]; ok {
			continue
		}
		c := utxoCoin{value: e.Value, height: int32(e.Height)}
		if e.Coinbase {
			c.flags |= utxoCoinFlagCoinbase
		}
		if len(e.PkScript) <= utxoInlineScript {
			c.pkLen = uint8(len(e.PkScript))
			copy(c.pk[:], e.PkScript)
		} else {
			c.flags |= utxoCoinFlagLongPk
			if u.longPk == nil {
				u.longPk = make(map[[36]byte][]byte)
			}
			u.longPk[k] = append([]byte(nil), e.PkScript...)
		}
		u.coins[k] = c
	}
}
