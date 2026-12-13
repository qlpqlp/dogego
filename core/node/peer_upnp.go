// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"strings"
	"sync"
)

var advertisedLocalMu sync.Mutex
var advertisedLocalIP net.IP
var advertisedLocalPort uint16

// SetMappedExternal records the router-mapped public endpoint (UPnP / NAT-PMP)
// and uses it as version.addrMe / self-addr when the address is publicly routable.
func localMethodRank(method string) int {
	switch {
	case method == "manual":
		return 3
	case method == "nat-pmp" || method == "gateway" || strings.HasPrefix(method, "upnp"):
		return 2
	case method == "peer" || method == "if":
		return 1
	default:
		return 0
	}
}

func (pm *PeerMgr) SetMappedExternal(host string, port int, method string) {
	if pm == nil {
		return
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if !IsIPPortRoutable(ip, uint16(port)) {
		return
	}
	pm.mu.Lock()
	if localMethodRank(method) < localMethodRank(pm.mappedMethod) {
		pm.mu.Unlock()
		return
	}
	pm.mappedExtHost = ip.String()
	pm.mappedExtPort = port
	pm.mappedMethod = method
	pm.mu.Unlock()
	setAdvertisedLocal(ip.String(), port)
}

// ClearMappedExternal clears the last UPnP mapping advertisement.
func (pm *PeerMgr) ClearMappedExternal() {
	if pm == nil {
		return
	}
	pm.mu.Lock()
	pm.mappedExtHost = ""
	pm.mappedExtPort = 0
	pm.mappedMethod = ""
	pm.mu.Unlock()
	clearAdvertisedLocal()
}

// MappedExternal returns the advertised public host:port and method ("upnp-igd2", …), or empty.
func (pm *PeerMgr) MappedExternal() (host string, port int, method string) {
	if pm == nil {
		return "", 0, ""
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.mappedExtHost, pm.mappedExtPort, pm.mappedMethod
}

func setAdvertisedLocal(host string, port int) {
	ip := net.ParseIP(host)
	advertisedLocalMu.Lock()
	defer advertisedLocalMu.Unlock()
	if !IsIPPortRoutable(ip, uint16(port)) {
		return
	}
	advertisedLocalIP = append(net.IP(nil), ip...)
	advertisedLocalPort = uint16(port)
}

func clearAdvertisedLocal() {
	advertisedLocalMu.Lock()
	advertisedLocalIP = nil
	advertisedLocalPort = 0
	advertisedLocalMu.Unlock()
}

// AdvertisedLocal returns the routable address placed in version.addrMe (Core GetLocalAddress).
func AdvertisedLocal() (net.IP, uint16) {
	advertisedLocalMu.Lock()
	defer advertisedLocalMu.Unlock()
	if advertisedLocalIP == nil || advertisedLocalPort == 0 {
		return nil, 0
	}
	return append(net.IP(nil), advertisedLocalIP...), advertisedLocalPort
}
