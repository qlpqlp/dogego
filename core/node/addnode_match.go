// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"strings"
)

// addnodeMatchesSession reports whether sessionAddr is the same peer as the addnode target.
// Outbound sessions must use the port you added. A different port is a different dial target.
func addnodeMatchesSession(added, sessionAddr string) bool {
	return addnodeMatchesPeer(added, sessionAddr, false)
}

// addnodeMatchesPeer is addnodeMatchesSession, plus an inbound session from the same
// host. Their source port is ephemeral, not the listen port stored in addnode.
func addnodeMatchesPeer(added, sessionAddr string, inbound bool) bool {
	if added == "" || sessionAddr == "" {
		return false
	}
	if added == sessionAddr {
		return true
	}
	ah, ap, err1 := net.SplitHostPort(added)
	sh, sp, err2 := net.SplitHostPort(sessionAddr)
	if err1 != nil || err2 != nil {
		return false
	}
	if hostsEqual(ah, sh) && (ap == sp || inbound) {
		return true
	}
	return false
}

func hostsEqual(a, b string) bool {
	aip := net.ParseIP(a)
	bip := net.ParseIP(b)
	if aip != nil && bip != nil {
		return aip.Equal(bip)
	}
	return strings.EqualFold(a, b)
}

// ConnectedAddressesForAddedNode returns Core-shaped address rows when a session matches added.
func (pm *PeerMgr) ConnectedAddressesForAddedNode(added string) []interface{} {
	if pm == nil || added == "" {
		return nil
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	for addr, link := range pm.sessions {
		inbound := link != nil && link.inbound
		if addnodeMatchesPeer(added, addr, inbound) {
			conn := "outbound"
			if inbound {
				conn = "inbound"
			}
			return []interface{}{
				map[string]interface{}{
					"address":   addr,
					"connected": conn,
				},
			}
		}
	}
	return nil
}
