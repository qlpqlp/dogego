// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
)

// Chainstate read counters. Connect speed during deep catch-up is bounded by
// how many coin lookups reach the disk and how long each one waits, so both are
// logged once a minute next to Pebble's own cache and filter hit counts.
var utxoReadStats struct {
	lookups   atomic.Int64 // prevouts asked for by prefetch
	memHits   atomic.Int64 // served from the in-memory working set
	dbGets    atomic.Int64 // Pebble point gets
	dbNanos   atomic.Int64 // wall time spent inside those gets
	fileReads atomic.Int64 // sstable ReadAt calls (pooled handle path, Windows)
	fileBytes atomic.Int64
	fileNanos atomic.Int64
}

var utxoReadStatsLog struct {
	mu   sync.Mutex
	at   time.Time
	prev [7]int64
	bc   [2]int64
	flt  [2]int64
}

const utxoReadStatsInterval = time.Minute

func maybeLogUtxoReadStats(d *utxoDB) {
	if d == nil || d.db == nil {
		return
	}
	g := &utxoReadStatsLog
	if !g.mu.TryLock() {
		return
	}
	defer g.mu.Unlock()
	now := time.Now()
	s := &utxoReadStats
	cur := [7]int64{s.lookups.Load(), s.memHits.Load(), s.dbGets.Load(), s.dbNanos.Load(),
		s.fileReads.Load(), s.fileBytes.Load(), s.fileNanos.Load()}
	m := d.db.Metrics()
	bc := [2]int64{m.BlockCache.Hits, m.BlockCache.Misses}
	flt := [2]int64{m.Filter.Hits, m.Filter.Misses}
	if g.at.IsZero() {
		g.at, g.prev, g.bc, g.flt = now, cur, bc, flt
		return
	}
	el := now.Sub(g.at)
	if el < utxoReadStatsInterval {
		return
	}
	var dl [7]int64
	for i := range cur {
		dl[i] = cur[i] - g.prev[i]
	}
	bh, bm := bc[0]-g.bc[0], bc[1]-g.bc[1]
	fh, fm := flt[0]-g.flt[0], flt[1]-g.flt[1]
	g.at, g.prev, g.bc, g.flt = now, cur, bc, flt
	sec := el.Seconds()
	avg := func(nanos, n int64) float64 {
		if n <= 0 {
			return 0
		}
		return float64(nanos) / float64(n) / 1e6
	}
	pct := func(a, b int64) float64 {
		if a+b <= 0 {
			return 0
		}
		return 100 * float64(a) / float64(a+b)
	}
	var lv strings.Builder
	for i, l := range m.Levels {
		if l.NumFiles == 0 {
			continue
		}
		fmt.Fprintf(&lv, " L%d=%d/%.1fG", i, l.NumFiles, float64(l.Size)/(1<<30))
	}
	applog.Line("utxo", fmt.Sprintf(
		"chainstate reads: %.0f lookups/s (%.1f%% in memory), %.0f db gets/s avg %.2fms, %.0f file reads/s avg %.2fms %.1fKiB, block cache %.1f%% hit (%.0f MiB), filter %.1f%% useful, files%s",
		float64(dl[0])/sec, pct(dl[1], dl[0]-dl[1]), float64(dl[2])/sec, avg(dl[3], dl[2]),
		float64(dl[4])/sec, avg(dl[6], dl[4]), func() float64 {
			if dl[4] <= 0 {
				return 0
			}
			return float64(dl[5]) / float64(dl[4]) / 1024
		}(),
		pct(bh, bm), float64(m.BlockCache.Size)/(1<<20), pct(fh, fm), lv.String()))
}
