// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"errors"
	"strings"
	"time"

	"dogego/applog"
)

const (
	peerMaintainerIntervalNormal = 40 * time.Second
	peerMaintainerIntervalIBD    = 12 * time.Second
	// peerMaintainerIntervalRefill applies while outbound relays are below
	// target. Core ThreadOpenConnections keeps dialing (500ms loop) until the
	// target is met; a 40s idle tick left a caught-up node on a thin mesh long
	// enough for peers and RPC clients to treat it as offline.
	peerMaintainerIntervalRefill = 2 * time.Second
	// Keep enough relay sockets during body IBD so getheaders/inv still have peers
	// while block-assist owns dedicated download lanes. 8 was starving the mesh.
	ibdOutboundRelayWant = 16
	outboundDialParallel = 8
	// Keep TCP connect short so dead addrbook entries release dial-gate slots quickly.
	outboundDialTimeout = 4 * time.Second
)

// ibdBlockSyncActive is true while forward raw block catch-up is in progress (not caught up).
func (pm *PeerMgr) ibdBlockSyncActive() bool {
	if pm == nil {
		return false
	}
	raw := pm.relayEnv.RawFill
	if raw == nil {
		return false
	}
	return raw.useShortReadDeadline()
}

func (pm *PeerMgr) maintainerTickInterval() time.Duration {
	return maintainerInterval(pm.txBroadcastNeedsPeers(), pm.outboundCount() < pm.outboundRelayWant(), pm.ibdBlockSyncActive())
}

func maintainerInterval(broadcastWaiting, belowTarget, ibd bool) time.Duration {
	// A wallet send is waiting and the mesh is thin. Refill relay peers on the
	// same cadence as the broadcast retry instead of the 40s idle tick.
	if broadcastWaiting {
		return txBroadcastTick
	}
	if belowTarget {
		return peerMaintainerIntervalRefill
	}
	if ibd {
		return peerMaintainerIntervalIBD
	}
	return peerMaintainerIntervalNormal
}

// resumeRedialRounds is how many back-to-back tryDialMore rounds the sleep-resume
// path runs. Each round fills up to outboundDialParallel slots and waits for its
// dials (at most outboundDialTimeout for connect plus the same for handshake), so
// six rounds rebuild a 16-relay mesh in well under a minute instead of leaving
// the remainder to the 12 to 40 s maintainer tick.
const resumeRedialRounds = 6

// redialBurstAfterResume rebuilds the outbound mesh after sleep/hibernate dropped
// the silent sockets. Runs in the background so the primary read loop is not
// blocked behind connect/handshake timeouts.
func (pm *PeerMgr) redialBurstAfterResume(ctx context.Context) {
	if pm == nil {
		return
	}
	go func() {
		for i := 0; i < resumeRedialRounds; i++ {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			if pm.outboundRelayWant()-pm.outboundCount() < 1 {
				return
			}
			pm.tryDialMore(ctx)
		}
	}()
}

func (pm *PeerMgr) maintainerOnce(ctx context.Context) {
	pm.EvictStaleRelayPeers()
	pm.dialMissingPreferred(ctx)
	pm.probeFeeler(ctx)
	pm.tryDialMore(ctx)
	if pm.ibdBlockSyncActive() {
		pm.probeFeeler(ctx)
	}
}

// dialMissingPreferred keeps manual addnode targets connected even when the
// normal outbound mesh is already full (IBD uses every relay slot). Custom
// listen ports are not the network default, so the gossip dialer skips them.
func (pm *PeerMgr) dialMissingPreferred(ctx context.Context) {
	if pm == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	pm.mu.Lock()
	prefer := append([]string(nil), pm.preferredAddrs...)
	pm.mu.Unlock()
	for _, addr := range prefer {
		addr = strings.TrimSpace(addr)
		if addr == "" || IsSelfAddr(addr) || pm.HasSession(addr) || len(pm.ConnectedAddressesForAddedNode(addr)) > 0 {
			continue
		}
		if !pm.beginAddnodeDial(addr) {
			continue
		}
		go func(addr string) {
			defer pm.endAddnodeDial(addr)
			dialCtx, cancel := context.WithTimeout(ctx, 2*outboundDialTimeout)
			defer cancel()
			if err := pm.dialOnce(dialCtx, ctx, addr); err != nil && ctx.Err() == nil && !errors.Is(err, ErrConnectedToSelf) {
				applog.Line("net", "addnode dial "+addr+": "+err.Error())
			}
		}(addr)
	}
}

// addnodeRetryInterval spaces maintainer redials of one addnode target, like
// Core ThreadOpenAddedConnections (60 s after a pass that tried a dial). The
// 2 s refill tick otherwise redialed unreachable or departing addnodes nonstop.
const addnodeRetryInterval = 60 * time.Second

func (pm *PeerMgr) beginAddnodeDial(addr string) bool {
	return pm.beginAddnodeDialAt(addr, time.Now())
}

func (pm *PeerMgr) beginAddnodeDialAt(addr string, now time.Time) bool {
	pm.addnodeDialMu.Lock()
	defer pm.addnodeDialMu.Unlock()
	if pm.addnodeDialing == nil {
		pm.addnodeDialing = map[string]struct{}{}
	}
	if _, ok := pm.addnodeDialing[addr]; ok {
		return false
	}
	if last, ok := pm.addnodeLastTry[addr]; ok && now.Sub(last) < addnodeRetryInterval {
		return false
	}
	if pm.addnodeLastTry == nil {
		pm.addnodeLastTry = map[string]time.Time{}
	}
	pm.addnodeLastTry[addr] = now
	pm.addnodeDialing[addr] = struct{}{}
	return true
}

func (pm *PeerMgr) endAddnodeDial(addr string) {
	pm.addnodeDialMu.Lock()
	delete(pm.addnodeDialing, addr)
	pm.addnodeDialMu.Unlock()
}
