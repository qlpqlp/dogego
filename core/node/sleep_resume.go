// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"sync"
	"sync/atomic"
	"time"

	"dogego/clock"
	"dogego/store"
)

const (
	// sleepResumeMinJump must be longer than a live P2P iteration that hits disk
	// (locator load, UTXO snapshot, aux backfill). 15s treated a 21s hitch as
	// hibernate and canceled dedicated getheaders (live: empty polls at 6385083).
	// Laptop sleep is minutes; 90s is still far below that.
	sleepResumeMinJump = 90 * time.Second
	// Header tip staleness is adaptive. Dogecoin targets 60 s per block but the
	// gaps are roughly exponential: ~13% of blocks take over 2 minutes and ~5%
	// over 3. A fixed 2-minute window therefore declared the tip stale several
	// times an hour while nothing was wrong, which made the watchdog interrupt
	// the dedicated header session, start background recovery and redial peers
	// (live: "wsasend: aborted by the software in your host machine" on getdata,
	// BIP152 high-bandwidth links never surviving long enough to send
	// cmpctblock). The window is headerTipStaleSpacingMult × the mean spacing of
	// the last headerTipStaleSpacingWindow headers, clamped to
	// [headerTipStaleFloor, headerTipStaleCeil]. At the 60 s target that is 10
	// minutes: P(gap > 10 × mean) = e^-10 ≈ 4.5e-5 per block, so a false
	// "stale" happens about once every couple of weeks instead of hourly.
	// Peers that are actually ahead (handshake height, inv, sendheaders) and
	// sleep/hibernate (DetectSleepResume) are detected independently of this
	// window, so waiting longer here only affects the "no peer claims to be
	// ahead" case, which is exactly when patience is right.
	headerTipStaleFloor         = 10 * time.Minute
	headerTipStaleCeil          = 30 * time.Minute
	headerTipStaleSpacingMult   = 10
	headerTipStaleSpacingWindow = 24
	// silentPeerAfterResume drops sockets that have not received a byte since before the jump.
	silentPeerAfterResume = 2 * time.Second
)

// recentHeaderSpacingSec is the mean nTime spacing of the last n headers ending
// at tip (0 when unknown or not monotonic enough to trust).
func recentHeaderSpacingSec(j *store.HeaderJournal, tip int64, n int64) int64 {
	if j == nil || tip <= 0 || n <= 0 {
		return 0
	}
	if n > tip {
		n = tip
	}
	newest := headerTipBlockTimeUnix(j, tip)
	oldest := headerTipBlockTimeUnix(j, tip-n)
	if newest <= 0 || oldest <= 0 || newest <= oldest {
		return 0
	}
	return (newest - oldest) / n
}

// headerTipStaleAfterFor is the adaptive stale window for the journal's tip.
func headerTipStaleAfterFor(j *store.HeaderJournal, tip int64) time.Duration {
	d := headerTipStaleFloor
	if mean := recentHeaderSpacingSec(j, tip, headerTipStaleSpacingWindow); mean > 0 {
		d = time.Duration(mean*headerTipStaleSpacingMult) * time.Second
	}
	if d < headerTipStaleFloor {
		d = headerTipStaleFloor
	}
	if d > headerTipStaleCeil {
		d = headerTipStaleCeil
	}
	return d
}

// resetBodyDownloadAfterResume forgets every getdata claim, batch slot and
// near-tip race memory. After sleep or hibernate each claim points at a socket
// the remote side has long since closed (Core drops a peer after 20 minutes of
// silence), so no block will ever arrive for it. Letting those claims age out
// one by one (8 s hole / 20 s ahead timeouts, then the 45 s zero-inflight
// stall timer) while the mesh was being redialed is how bodies trailed the
// header tip for many minutes after wake. Returns how many claims were dropped.
func (s *progressiveRawState) resetBodyDownloadAfterResume() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	n := len(s.inFlight)
	for lane, slot := range s.activeBatch {
		if slot != nil && slot.cancel != nil {
			slot.cancel()
		}
		delete(s.activeBatch, lane)
	}
	s.inFlight = make(map[int64][32]byte)
	s.inFlightLane = make(map[int64]int)
	s.inFlightAt = make(map[int64]time.Time)
	s.bodyLeases = make(map[int64]*bodyLease)
	s.laneDownloadSince = make(map[int]time.Time)
	s.heightPeerMiss = nil
	s.stallingSince = time.Time{}
	s.softStallPeer = ""
	s.softStallAt = time.Time{}
	s.idleFull = false
	s.signalHoleReclaimLocked()
	s.mu.Unlock()

	s.tipRaceMu.Lock()
	s.tipRaceHole = -1
	s.tipRaceAsked = nil
	s.tipRaceLastAsk = time.Time{}
	s.tipRaceMu.Unlock()
	return n
}

// activityRingEntries is the in-memory activity log depth behind /api/logs.
const activityRingEntries = 5000

// sleepResumeHint is shown on the Sync tab instead of the generic "journal
// rewound" text while the node reconnects after wake.
const sleepResumeHint = "Resumed from sleep or hibernate - reconnecting peers and catching up headers and blocks."

// DetectSleepResume is true when wall time skipped ahead of the last live P2P loop tick.
// Stamp lastLiveLoopAt when that loop actually starts: a multi-minute startup probe is not hibernate.
func DetectSleepResume(last, now time.Time) (slept time.Duration, ok bool) {
	if last.IsZero() || now.IsZero() || now.Before(last) {
		return 0, false
	}
	d := now.Sub(last)
	if d < sleepResumeMinJump {
		return 0, false
	}
	return d, true
}

// sleepWatchTick is the idle watcher period. The watcher does no other work,
// so only an OS suspend can stretch the gap between its ticks to minutes.
const sleepWatchTick = 5 * time.Second

// p2pLoopSlowLog reports a live loop iteration long enough to starve peers.
const p2pLoopSlowLog = 30 * time.Second

var (
	sleepWatchOnce    sync.Once
	sleepWatchPending atomic.Int64
)

// startSleepWatch arms the suspend detector. A gap between P2P loop ticks
// cannot tell sleep from a loop blocked on disk or a lock (live: 1-2 minute
// stalls on a NUCBOX were taken as hibernate and wiped the mempool each time).
// Wall time is compared with the monotonic reading stripped: Go's monotonic
// clock stops during suspend on Linux, the wall clock never does.
func startSleepWatch() {
	sleepWatchOnce.Do(func() {
		go func() {
			t := time.NewTicker(sleepWatchTick)
			defer t.Stop()
			last := time.Now().Round(0)
			for range t.C {
				now := time.Now().Round(0)
				if d, ok := DetectSleepResume(last, now); ok {
					sleepWatchPending.Add(int64(d))
				}
				last = now
			}
		}()
	})
}

// consumeSleepJump returns the suspend time the watcher saw since the last call.
func consumeSleepJump() (time.Duration, bool) {
	d := time.Duration(sleepWatchPending.Swap(0))
	return d, d > 0
}

// HeaderTipStale is true when the local header tip block time is older than
// the adaptive stale window (headerTipStaleAfterFor) versus nowUnix. Handshake
// StartHeight matching the local tip must not hide this (live: 2h old tip,
// peers still advertised 6383292).
func HeaderTipStale(j *store.HeaderJournal, nowUnix int64) bool {
	if j == nil || nowUnix <= 0 {
		return false
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return true
	}
	t := headerTipBlockTimeUnix(j, tip)
	if t <= 0 {
		return false
	}
	return nowUnix-t > int64(headerTipStaleAfterFor(j, tip).Seconds())
}

// HeaderTipStaleNow is HeaderTipStale versus wall clock. Do not use peer-adjusted
// network time here: after sleep the mesh nTime can be as old as the local tip.
func HeaderTipStaleNow(j *store.HeaderJournal) bool {
	return HeaderTipStale(j, clock.UnixNow())
}

// ShouldChaseNetworkHeaderTip is true when any peer is ahead or the local header
// nTime is stale versus wall clock (sleep/hibernate, dead mesh, snapshot heights).
func ShouldChaseNetworkHeaderTip(j *store.HeaderJournal, peerStart int32, nowUnix int64) bool {
	if headersBehindPeerTip(j, peerStart) {
		return true
	}
	return HeaderTipStale(j, nowUnix)
}
