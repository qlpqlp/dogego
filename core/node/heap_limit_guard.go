// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"runtime/metrics"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/mempressure"
	"dogego/store"
)

const (
	heapGuardPoll = 15 * time.Second
	// heapGuardLiveFrac: live heap above this share of the soft limit means the GC
	// is running back-to-back (Go's limiter then takes up to half of every CPU).
	heapGuardLiveFrac = 0.85
)

// hardFlushMinWorkingSet is the coin working set below which a hard-pressure
// flush cannot reclaim anything worth an fsync.
const hardFlushMinWorkingSet = 384 << 20

// heapGuardCanReclaim reports whether a chainstate flush can lower the live heap
// enough to be worth its fsync (the rule flushUtxoSingleFlight applies). The
// guard's log line uses it so it does not promise a flush that will not run.
func heapGuardCanReclaim(coinBytes int64, diskBacked bool) bool {
	return diskBacked && coinBytes >= hardFlushMinWorkingSet
}

// heapOverLimit is set when /gc/heap/live:bytes stays above the process soft cap.
// Connect catch-up checks this so it stops dirtying the UTXO map while Flush runs.
var heapOverLimit atomic.Bool

// HeapOverLimit reports whether live heap is above the process_ram soft ceiling.
func HeapOverLimit() bool {
	return heapOverLimit.Load()
}

// gcLiveAndCPU reads the live heap after the last mark and total GC CPU seconds.
func gcLiveAndCPU() (live int64, gcCPU float64, totalCPU float64, ok bool) {
	samples := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/total:cpu-seconds"},
	}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindUint64 ||
		samples[1].Value.Kind() != metrics.KindFloat64 ||
		samples[2].Value.Kind() != metrics.KindFloat64 {
		return 0, 0, 0, false
	}
	return int64(samples[0].Value.Uint64()), samples[1].Value.Float64(), samples[2].Value.Float64(), true
}

// startHeapLimitGuard watches live heap against the Go soft memory limit. When live
// data approaches the limit the collector runs continuously and ConnectBlock, header
// apply and the dashboard all starve.
//
// The limit is a ceiling (auto default ~35% of RAM on small hosts, or process_ram_mb).
// SetMemoryLimit cannot free retained objects; the guard flushes the UTXO working set
// and pauses connect catch-up until live heap falls. dbcache is sized to fit under the
// cap; the UTXO set spills to the on-disk chainstate.
func startHeapLimitGuard(ctx context.Context, limitBytes int64, explicit bool, utxo func() *store.UtxoCache) {
	if limitBytes <= 0 {
		return
	}
	go func() {
		limit := limitBytes
		var lastGC, lastTotal float64
		var lastWarn time.Time
		var lastFlush time.Time
		t := time.NewTicker(heapGuardPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if capBytes := mempressure.InstanceCapBytes(); capBytes > 0 {
				limit = capBytes
			}
			live, gcCPU, totalCPU, ok := gcLiveAndCPU()
			if !ok {
				continue
			}
			gcShare := 0.0
			if d := totalCPU - lastTotal; d > 0 && lastTotal > 0 {
				gcShare = (gcCPU - lastGC) / d
			}
			lastGC, lastTotal = gcCPU, totalCPU
			over := float64(live) >= float64(limit)*heapGuardLiveFrac
			heapOverLimit.Store(over)
			if !over {
				continue
			}
			// Spill dirty coins so GC can reclaim. Debounce: connect and the RAM
			// governor also flush under hard pressure. flushUtxoSingleFlight
			// skips a working set too small to be worth the fsync.
			if utxo != nil && time.Since(lastFlush) >= 15*time.Second {
				if u := utxo(); u != nil && flushUtxoSingleFlight(u) {
					lastFlush = time.Now()
				}
			}
			if time.Since(lastWarn) < 5*time.Minute {
				continue
			}
			lastWarn = time.Now()
			coins, budget, disk, coinBytes := int64(0), int64(0), false, int64(0)
			if utxo != nil {
				if u := utxo(); u != nil {
					coins = int64(u.WorkingSetCoins())
					budget = u.BudgetBytes()
					disk = u.DiskBacked()
					coinBytes = u.ApproxMemoryBytes()
				}
			}
			canReclaim := heapGuardCanReclaim(coinBytes, disk)
			detail := fmt.Sprintf("utxo working set %d coins, budget %.2f GiB, disk_backed=%v",
				coins, float64(budget)/(1<<30), disk)
			ceiling := "cap"
			if explicit {
				ceiling = "process_ram_mb ceiling"
			}
			action := "flushing the chainstate; connect waits while the coin cache is over its budget"
			if !canReclaim {
				action = "the coin cache is too small to free it, so no flush; connect keeps running"
			}
			applog.Line("mem", fmt.Sprintf("heap guard: live heap %.2f GiB is at the %.2f GiB %s (GC %.0f%% of CPU); %s (%s)",
				float64(live)/(1<<30), float64(limit)/(1<<30), ceiling, 100*gcShare, action, detail))
		}
	}()
}
