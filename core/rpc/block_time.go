// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import "dogego/clock"

// blockTimeAboveMTP is the header nTime for a block built on a parent whose
// median time past is mtp. Validation requires nTime strictly above that median.
func blockTimeAboveMTP(mtp int64) int64 {
	cur := clock.UnixNow()
	if cur <= mtp {
		return mtp + 1
	}
	return cur
}
