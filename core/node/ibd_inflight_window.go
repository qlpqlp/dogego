// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "time"

// Claim planning runs once per received block on every sync lane. It used to copy the whole
// in-flight map two or three times per call and count a lane's claims by scanning every
// entry; at a 4096-deep pipe that was ~1.2 ms of allocation under the shared state mutex,
// so faster downloads made planning slower. inFlightWindow answers the same questions
// (busy? claimed when? how many?) from one pass into a flat array.
type inFlightWindow struct {
	lo    int64
	at    []int64 // per height offset: 0 free, inFlightClaimTimeUnknown busy, else claim unixnano
	total int     // in-flight heights across all lanes
	lane  int     // in-flight heights owned by the planning lane
}

// inFlightClaimTimeUnknown marks a height that is claimed but has no recorded claim time.
// Such heights stay eligible for a racing lane, matching the old missing-key behaviour.
const inFlightClaimTimeUnknown = int64(-1)

// maxInFlightWindowSpan bounds the flat array (128 KiB) if a caller passes a huge range.
// The IBD download window is 4096 heights and the scan gives up after walkCap (8192)
// candidates, so this never clamps in practice.
const maxInFlightWindowSpan = 1 << 14

func (w *inFlightWindow) busy(h int64) bool {
	if w == nil {
		return false
	}
	i := h - w.lo
	if i < 0 || i >= int64(len(w.at)) {
		return false
	}
	return w.at[i] != 0
}

func (w *inFlightWindow) claimedAt(h int64) (time.Time, bool) {
	if w == nil {
		return time.Time{}, false
	}
	i := h - w.lo
	if i < 0 || i >= int64(len(w.at)) {
		return time.Time{}, false
	}
	v := w.at[i]
	if v == 0 || v == inFlightClaimTimeUnknown {
		return time.Time{}, false
	}
	return time.Unix(0, v), true
}

func (w *inFlightWindow) count() int {
	if w == nil {
		return 0
	}
	return w.total
}

func (w *inFlightWindow) laneCount() int {
	if w == nil {
		return 0
	}
	return w.lane
}

// snapshotInFlightWindowLocked builds the view for [lo, hi] and returns the clamped hi.
// Caller must hold s.mu.
func (s *progressiveRawState) snapshotInFlightWindowLocked(lo, hi int64, lane int) (*inFlightWindow, int64) {
	if lo < 0 {
		lo = 0
	}
	if hi < lo {
		hi = lo - 1
	}
	span := hi - lo + 1
	if span < 0 {
		span = 0
	}
	if span > maxInFlightWindowSpan {
		span = maxInFlightWindowSpan
		hi = lo + span - 1
	}
	w := &inFlightWindow{lo: lo, at: make([]int64, span)}
	if s == nil {
		return w, hi
	}
	s.ensureBodyLeasesLocked()
	w.total = len(s.bodyLeases)
	for h, lease := range s.bodyLeases {
		if lease != nil && lease.ownerLane == lane {
			w.lane++
		}
		i := h - lo
		if i < 0 || i >= span {
			continue
		}
		if lease != nil && !lease.claimedAt.IsZero() {
			w.at[i] = lease.claimedAt.UnixNano()
		} else {
			w.at[i] = inFlightClaimTimeUnknown
		}
	}
	return w, hi
}

// inFlightSweepInterval throttles the O(in-flight) timeout sweep. Claim planning runs per
// received block; the timeouts it enforces are seconds-scale, so sweeping on every claim
// only burned CPU under the shared mutex.
const inFlightSweepInterval = 200 * time.Millisecond

// maybeExpireStaleInFlightLocked runs expireStaleInFlightLocked at most once per
// inFlightSweepInterval. Caller must hold s.mu.
func (s *progressiveRawState) maybeExpireStaleInFlightLocked(cont int64) int {
	if s == nil {
		return 0
	}
	now := time.Now()
	if !s.lastInFlightSweepAt.IsZero() && now.Sub(s.lastInFlightSweepAt) < inFlightSweepInterval {
		return 0
	}
	s.lastInFlightSweepAt = now
	return s.expireStaleInFlightLocked(cont)
}

// maybeReleaseStaleInFlightBelowContiguousLocked sweeps claims below the contiguous tip only
// when coverage actually moved. Caller must hold s.mu.
func (s *progressiveRawState) maybeReleaseStaleInFlightBelowContiguousLocked(cont int64) int {
	if s == nil {
		return 0
	}
	if s.belowContSwept && s.lastBelowContSweep == cont {
		return 0
	}
	s.belowContSwept = true
	s.lastBelowContSweep = cont
	return s.releaseStaleInFlightBelowContiguousLocked(cont)
}
