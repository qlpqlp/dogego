// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package clock

// NetworkUnix returns UnixNow adjusted by median peer time offset (Core GetTime analogue).
// The offset is clamped to ±70 minutes (Core DEFAULT_MAX_TIME_ADJUSTMENT) so stale
// handshake offsets (hibernate/resume, bad peers) cannot skew consensus time checks.
func NetworkUnix(medianPeerOffsetSec int32) int64 {
	const maxAdj = 70 * 60
	off := int64(medianPeerOffsetSec)
	if off > maxAdj || off < -maxAdj {
		off = 0
	}
	return UnixNow() + off
}
