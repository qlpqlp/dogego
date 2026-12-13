// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"

	"dogego/applog"
)

// DiscoverLocalInterfaces adds public NIC addresses to the advertise map (Core Discover / -discover).
// Private LAN addresses are ignored: they cannot receive inbound from the public network.
func (pm *PeerMgr) DiscoverLocalInterfaces() {
	if pm == nil {
		return
	}
	pm.mu.Lock()
	listenOn := pm.p2p.Listen
	port := pm.listenPort
	pm.mu.Unlock()
	if !listenOn || port <= 0 {
		return
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return
	}
	n := 0
	for _, a := range addrs {
		ip := ipFromAddr(a)
		if !IsIPRoutable(ip) {
			continue
		}
		pm.SetMappedExternal(ip.String(), port, "if")
		n++
	}
	if n > 0 {
		pm.AdvertiseLocal()
		if ip, port := AdvertisedLocal(); IsIPPortRoutable(ip, port) {
			applog.Line("net", "discover: advertising local interface "+net.JoinHostPort(ip.String(), itoa(int(port))))
		}
	}
}

func ipFromAddr(a net.Addr) net.IP {
	switch v := a.(type) {
	case *net.IPNet:
		return v.IP
	case *net.IPAddr:
		return v.IP
	default:
		return nil
	}
}
