// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"dogego/applog"
)

// RPCAllowList restricts JSON-RPC clients by source IP (Core -rpcallowip).
// Loopback is always permitted. When no subnets are configured, only loopback may connect.
type RPCAllowList struct {
	nets []*net.IPNet
	ips  []net.IP
}

// ParseRPCAllowList parses Core-style rpcallowip entries (IP, CIDR, or IP/mask).
func ParseRPCAllowList(specs []string) (*RPCAllowList, error) {
	a := &RPCAllowList{}
	for _, spec := range specs {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		if strings.Contains(spec, "/") {
			ipNet, err := parseRPCAllowNet(spec)
			if err != nil {
				return nil, fmt.Errorf("invalid rpcallowip %q: %w", spec, err)
			}
			a.nets = append(a.nets, ipNet)
			continue
		}
		ip := canonRPCIP(net.ParseIP(spec))
		if ip == nil {
			return nil, fmt.Errorf("invalid rpcallowip %q", spec)
		}
		a.ips = append(a.ips, ip)
	}
	return a, nil
}

// parseRPCAllowNet accepts CIDR or Core IP/mask (192.168.1.0/255.255.255.0).
func parseRPCAllowNet(spec string) (*net.IPNet, error) {
	if _, ipNet, err := net.ParseCIDR(spec); err == nil {
		return ipNet, nil
	}
	host, mask, ok := strings.Cut(spec, "/")
	if !ok {
		return nil, fmt.Errorf("not a network")
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	m := net.ParseIP(strings.TrimSpace(mask))
	if ip == nil || m == nil {
		return nil, fmt.Errorf("not a network")
	}
	if ip4, m4 := ip.To4(), m.To4(); ip4 != nil && m4 != nil {
		mask4 := net.IPMask(m4)
		return &net.IPNet{IP: ip4.Mask(mask4), Mask: mask4}, nil
	}
	ip16, m16 := ip.To16(), m.To16()
	if ip16 == nil || m16 == nil {
		return nil, fmt.Errorf("not a network")
	}
	mask16 := net.IPMask(m16)
	return &net.IPNet{IP: ip16.Mask(mask16), Mask: mask16}, nil
}

// canonRPCIP folds IPv4-mapped IPv6 (::ffff:a.b.c.d) to IPv4 so rpcallowip matches dual-stack sockets.
func canonRPCIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return append(net.IP(nil), v4...)
	}
	return append(net.IP(nil), ip.To16()...)
}

// Permits reports whether ip may use JSON-RPC (loopback always allowed).
func (a *RPCAllowList) Permits(ip net.IP) bool {
	ip = canonRPCIP(ip)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if a == nil {
		return false
	}
	for _, n := range a.ips {
		if ip.Equal(canonRPCIP(n)) {
			return true
		}
	}
	for _, n := range a.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func clientIP(r *http.Request) net.IP {
	if r == nil {
		return nil
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return canonRPCIP(net.ParseIP(host))
}

// rpcDenyLogMax bounds the per-IP log throttle (internet scanners rotate addresses).
const rpcDenyLogMax = 1024

var (
	rpcDenyLogMu sync.Mutex
	rpcDenyLog   = map[string]time.Time{}
)

func logRPCDenied(ip net.IP) {
	key := "unknown"
	if ip != nil {
		key = ip.String()
	}
	now := time.Now()
	rpcDenyLogMu.Lock()
	if prev, ok := rpcDenyLog[key]; ok && now.Sub(prev) < time.Minute {
		rpcDenyLogMu.Unlock()
		return
	}
	if len(rpcDenyLog) >= rpcDenyLogMax {
		for k, t := range rpcDenyLog {
			if now.Sub(t) >= time.Minute {
				delete(rpcDenyLog, k)
			}
		}
		if len(rpcDenyLog) >= rpcDenyLogMax {
			rpcDenyLogMu.Unlock()
			return
		}
	}
	rpcDenyLog[key] = now
	rpcDenyLogMu.Unlock()
	applog.Line("rpc", "JSON-RPC denied for "+key+" (add this address to rpcallowip)")
}

func wrapRPCAllowIP(allow *RPCAllowList, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if !allow.Permits(ip) {
			logRPCDenied(ip)
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
