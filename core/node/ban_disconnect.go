// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"net"
)

// DisconnectBanned closes active sessions whose remote IP matches an active ban.
// Skips the primary sync peer (operator misbehavior bans); download bans use DisconnectPeerForBan.
func (pm *PeerMgr) DisconnectBanned(isBanned func(net.IP) bool) int {
	if pm == nil || isBanned == nil {
		return 0
	}
	pm.mu.Lock()
	var targets []string
	for addr, link := range pm.sessions {
		if link == nil || link.primary {
			continue
		}
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			continue
		}
		ip := net.ParseIP(host)
		if ip != nil && isBanned(ip) {
			targets = append(targets, addr)
		}
	}
	pm.mu.Unlock()
	for _, addr := range targets {
		_ = pm.DisconnectPeer(addr)
	}
	return len(targets)
}

// DisconnectPeerForBan closes any session matching addr, including the primary sync peer.
// Used after download/handshake bans so DogeGo stops requesting blocks or headers from that host.
func (pm *PeerMgr) DisconnectPeerForBan(addr string) error {
	if pm == nil {
		return fmt.Errorf("multi-peer P2P is not active")
	}
	if addr == "" {
		return fmt.Errorf("empty peer address")
	}
	pm.mu.Lock()
	target := ""
	for sessionAddr := range pm.sessions {
		if addnodeMatchesSession(addr, sessionAddr) {
			target = sessionAddr
			break
		}
	}
	isPrimary := target != "" && (target == pm.primary || addnodeMatchesSession(addr, pm.primary))
	pm.mu.Unlock()
	if target == "" {
		return fmt.Errorf("Node not found in connected nodes")
	}
	if isPrimary {
		// Close the socket so run.go's primary read loop exits and redials a non-banned peer.
		pm.mu.Lock()
		link := pm.sessions[target]
		if link != nil && link.conn != nil {
			_ = link.conn.Close()
		}
		if link != nil && link.cancel != nil {
			link.cancel()
		}
		delete(pm.sessions, target)
		if pm.primary == target {
			pm.primary = ""
		}
		var order []string
		for _, a := range pm.order {
			if a != target {
				order = append(order, a)
			}
		}
		pm.order = order
		env := pm.relayEnv
		pm.mu.Unlock()
		if link != nil {
			pm.cleanupRemovedPeer(target, env)
		}
		return nil
	}
	pm.removeSession(target)
	return nil
}
