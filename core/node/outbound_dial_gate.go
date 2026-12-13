// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"time"
)

// MemeBlocks keeps at most P2PParallel (~16) live peer sessions and only dials when
// under that cap. DogeGo previously stampeded header-recovery (48) + relay (8) +
// assist workers at once, leaving dozens of SynSent sockets and i/o timeouts.
const maxOutboundDialInFlight = 16

var outboundDialSem = make(chan struct{}, maxOutboundDialInFlight)

// acquireOutboundDial reserves one global outbound dial slot (TCP connect + handshake).
// Returns false if ctx cancels before a slot is free.
func acquireOutboundDial(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case outboundDialSem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func releaseOutboundDial() {
	select {
	case <-outboundDialSem:
	default:
	}
}

// outboundDialInFlight reports how many dials currently hold the gate (tests / diagnostics).
func outboundDialInFlight() int {
	return len(outboundDialSem)
}

// withOutboundDial runs fn while holding a dial slot. If the slot cannot be acquired
// before timeout, fn is not called and acquireOK is false.
func withOutboundDial(ctx context.Context, timeout time.Duration, fn func(context.Context) error) (acquireOK bool, err error) {
	if timeout <= 0 {
		timeout = outboundDialTimeout
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if !acquireOutboundDial(dctx) {
		return false, dctx.Err()
	}
	defer releaseOutboundDial()
	return true, fn(dctx)
}
