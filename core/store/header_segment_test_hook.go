// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import "time"

// stallAfterHeaderSegTmpWrite blocks header segment append after .tmp write (subprocess kill tests).
var stallAfterHeaderSegTmpWrite time.Duration

// testBeforeSegmentRelock runs after the segment temp is written and before the
// tip is committed. Tests append on the other path to prove a stale writer does
// not publish over the new tip. Nil in production.
var testBeforeSegmentRelock func()

// StallAfterHeaderSegTmpWriteForTest blocks segment append after .tmp write until process kill.
func StallAfterHeaderSegTmpWriteForTest(d time.Duration) { stallAfterHeaderSegTmpWrite = d }
