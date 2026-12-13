// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"sync/atomic"
	"time"

	"dogego/ui"
)

// publishTrayActivity keeps the system-tray animation in step with live peers and mining.
func publishTrayActivity(ctx context.Context, mining *atomic.Bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	publish := func() {
		peers := 0
		if pm := livePeerMgr.Load(); pm != nil {
			peers = pm.SessionCount()
		}
		on := mining != nil && mining.Load()
		ui.SetTrayActivity(peers, on)
	}
	publish()
	for {
		select {
		case <-ctx.Done():
			ui.SetTrayActivity(0, false)
			return
		case <-tick.C:
			publish()
		}
	}
}
