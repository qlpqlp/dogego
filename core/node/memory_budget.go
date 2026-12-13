// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"fmt"
	"os"
	"time"

	"dogego/applog"
	"dogego/mempressure"
	"dogego/store"
)

// startSharedMemoryBudget publishes this process into the datadir lease file
// and asks the governor to use a share of the machine budget. Mainnet and
// testnet are separate processes, so the file is the coordination point.
func startSharedMemoryBudget(dataDir, network string, configuredBytes int64) {
	var claim int64
	var logged int64
	var loggedHeld bool
	var warnedBelowNeed time.Time
	mempressure.SetShareCap(func(rss, total, floor int64) int64 {
		avail := int64(-1)
		if free := systemFreeMemoryMB(); free >= 0 {
			avail = free << 20
		}
		if ctot := systemTotalMemoryMB(); ctot > 0 {
			b := ctot << 20
			if total <= 0 || b < total {
				total = b
			}
		}
		pid := os.Getpid()
		leases, err := store.PeekMemoryLeases(dataDir, time.Now())
		other := int64(0)
		live := 1
		dogegoRSS := rss
		if dogegoRSS < 0 {
			dogegoRSS = 0
		}
		if err == nil {
			for _, l := range leases {
				if l.PID == pid {
					continue
				}
				live++
				if l.RSS > 0 {
					dogegoRSS += l.RSS
				}
				if l.Claim > l.RSS {
					other += l.Claim
				} else if l.RSS > 0 {
					other += l.RSS
				}
			}
		}
		budget := mempressure.CombinedBudgetBytes(total, mempressure.AvailableForBudget(avail, dogegoRSS))
		desired := mempressure.DesiredClaim(budget, configuredBytes, other, live)
		next, held := shareClaim(claim, desired, floor, configuredBytes)
		claim = next
		if configuredBytes > 0 && floor > configuredBytes && time.Since(warnedBelowNeed) >= 30*time.Minute {
			warnedBelowNeed = time.Now()
			applog.Line("mem", fmt.Sprintf("process RAM ceiling %.2f GiB is under the %.2f GiB this node needs to keep working, so RAM pressure stays on. Raise process_ram_mb, or run one network at a time on this machine.",
				float64(configuredBytes)/(1<<30), float64(floor)/(1<<30)))
		}
		if _, err2 := store.UpdateMemoryLeases(dataDir, store.MemoryLease{
			PID: pid, Network: network, Claim: next, RSS: rss,
		}, time.Now()); err2 != nil && err == nil {
			err = err2
		}
		mempressure.NoteHostMemory(avail, budget, mempressure.ProfileName(total), live)
		if next > 0 && (logged == 0 || next-logged >= 64<<20 || logged-next >= 64<<20 || held != loggedHeld) {
			logged = next
			loggedHeld = held
			note := ""
			if held {
				note = "; held above its share because the rest of this node's memory cannot be spilled to disk"
			}
			applog.Line("mem", fmt.Sprintf("shared RAM budget: this process %.2f GiB of %.2f GiB machine budget (%s, %d live processes)%s",
				float64(next)/(1<<30), float64(budget)/(1<<30), mempressure.ProfileName(total), live, note))
		}
		_ = err
		return next
	})
}

// shareClaim moves this process's ceiling toward its share of the machine
// budget without going under floor, the memory it cannot release plus working
// room. held reports that the floor, not the budget, set the result.
//
// The share alone ignores what a process needs. On an 8 GiB dual node the two
// shares of a 2.59 GiB budget came to 0.85 GiB for a mainnet process with
// 1.3 GiB of live heap and 0.35 GiB for a testnet process at 0.67 GiB. Both sat
// at hard pressure for hours with nothing left to spill. An explicit
// process_ram_mb is still the upper bound.
func shareClaim(current, desired, floor, configured int64) (next int64, held bool) {
	if desired <= 0 && floor > 0 {
		// Peers already fill the budget. Walk down to the floor instead of
		// keeping whatever was claimed while this process ran alone.
		desired = floor
	}
	next = mempressure.StepClaim(current, desired)
	if floor > 0 && next < floor {
		// Raising is immediate: every poll spent under the floor is spent at hard.
		next = floor
		held = true
	}
	if configured > 0 && next > configured {
		next = configured
		held = false
	}
	return next, held
}

// reclaimableMemoryBytes is what a hard-pressure spill can take out of RAM:
// the coin working set (a chainstate flush) and block bodies queued for disk.
// Pebble's block cache is not counted. It kept its size under hard pressure.
// A cache with no disk behind it has nowhere to spill, so it is not counted either.
func reclaimableMemoryBytes(u *store.UtxoCache, diskBacked bool, rb *store.RawBlockStore) int64 {
	n := int64(0)
	if u != nil && diskBacked {
		n += u.ApproxMemoryBytes()
	}
	if rb != nil {
		n += rb.WriteBehindQueuedBytes()
	}
	if n < 0 {
		return 0
	}
	return n
}

func memoryLiveStats(bs *BlockStoreCtx, raw *progressiveRawState, rb *store.RawBlockStore) mempressure.LiveStats {
	var stats mempressure.LiveStats
	if rb != nil {
		stats.WriteBehindBytes = rb.WriteBehindQueuedBytes()
	}
	if bs != nil && bs.Utxo != nil {
		stats.UTXOWorkingSetBytes = bs.Utxo.ApproxMemoryBytes()
		stats.PebbleCacheBytes = bs.Utxo.PebbleBlockCacheBytes()
		stats.IndexLag = indexLagBlocks(bs)
	}
	if raw != nil {
		inFlight, workers := raw.downloadQueueStats()
		stats.DownloadInFlight = inFlight
		stats.Workers = workers
	}
	return stats
}

func indexLagBlocks(bs *BlockStoreCtx) int64 {
	if bs == nil || bs.Journal == nil {
		return 0
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return 0
	}
	lag := int64(0)
	if through := TxIndexThrough(); through >= 0 && tip > through {
		lag = tip - through
	}
	if through := FilterIndexThrough(); through >= 0 && tip-through > lag {
		lag = tip - through
	}
	return lag
}
