// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"time"

	"dogego/applog"
)

const (
	relayPeerMaxIdle           = 25 * time.Minute
	relayPeerMinAgeBeforeEvict = 5 * time.Minute
)

// EvictStaleRelayPeers disconnects outbound relay links with no recent inbound traffic (Core-style slot recycling).
func (pm *PeerMgr) EvictStaleRelayPeers() int {
	if pm == nil {
		return 0
	}
	// Keep the sockets that can carry a wallet send. Idle eviction resumes
	// once a peer has fetched the tx or it has left the mempool.
	if k := pm.txBroadcastKeeper(); k != nil && k.HasPending() {
		return 0
	}
	now := time.Now()
	var victims []string
	pm.mu.Lock()
	for addr, l := range pm.sessions {
		if l == nil || l.primary || l.inbound {
			continue
		}
		if now.Sub(l.since) < relayPeerMinAgeBeforeEvict {
			continue
		}
		last := l.lastRecv
		if last.IsZero() {
			last = l.since
		}
		if now.Sub(last) > relayPeerMaxIdle {
			victims = append(victims, addr)
		}
	}
	pm.mu.Unlock()
	for _, addr := range victims {
		applog.Line("net", "evicting idle relay peer "+addr)
		_ = pm.DisconnectPeer(addr)
	}
	return len(victims)
}

// DisconnectSilentRelays drops outbound non-primary peers with no inbound traffic for maxIdle.
// Used after sleep/hibernate so half-open sockets do not occupy the mesh for 25 minutes.
func (pm *PeerMgr) DisconnectSilentRelays(maxIdle time.Duration) int {
	return pm.disconnectSilent(maxIdle, false)
}

// DisconnectSilentPeersAfterResume is DisconnectSilentRelays plus inbound sessions.
// An inbound socket that has not received a byte since before the jump is just as
// dead as an outbound one: the remote closed it hours ago, and it kept counting
// toward the mesh, holding getdata claims and a slot in bodyRaceWriters.
func (pm *PeerMgr) DisconnectSilentPeersAfterResume(maxIdle time.Duration) int {
	return pm.disconnectSilent(maxIdle, true)
}

func (pm *PeerMgr) disconnectSilent(maxIdle time.Duration, includeInbound bool) int {
	if pm == nil || maxIdle <= 0 {
		return 0
	}
	now := time.Now()
	var victims []string
	pm.mu.Lock()
	for addr, l := range pm.sessions {
		if l == nil || l.primary || (l.inbound && !includeInbound) {
			continue
		}
		last := l.lastRecv
		if last.IsZero() {
			last = l.since
		}
		if now.Sub(last) > maxIdle {
			victims = append(victims, addr)
		}
	}
	pm.mu.Unlock()
	for _, addr := range victims {
		applog.Line("net", "dropping silent relay after resume "+addr)
		_ = pm.DisconnectPeer(addr)
	}
	return len(victims)
}
