// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "net"

// LocalAddressRows returns Core-shaped localaddresses entries for getnetworkinfo.
func (pm *PeerMgr) LocalAddressRows() []map[string]interface{} {
	if pm == nil {
		return nil
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	type addrKey struct {
		host string
		port int
	}
	seen := make(map[addrKey]struct{})
	var out []map[string]interface{}
	add := func(host string, port, score int) {
		if host == "" || port <= 0 {
			return
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			host = "0.0.0.0"
		}
		k := addrKey{host: host, port: port}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, map[string]interface{}{
			"address": host,
			"port":    port,
			"score":   score,
		})
	}
	if ip, port := AdvertisedLocal(); IsIPPortRoutable(ip, port) {
		add(ip.String(), int(port), 10)
	}
	if pm.mappedExtHost != "" && pm.mappedExtPort > 0 {
		if ip := net.ParseIP(pm.mappedExtHost); IsIPPortRoutable(ip, uint16(pm.mappedExtPort)) {
			add(pm.mappedExtHost, pm.mappedExtPort, 8)
		}
	}
	if pm.p2p.Listen && pm.listenPort > 0 {
		host := pm.listenHost
		if host == "" {
			host = "0.0.0.0"
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			host = "0.0.0.0"
		}
		add(host, pm.listenPort, 4)
	}
	return out
}
