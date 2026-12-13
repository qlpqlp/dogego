// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

// Package p2p provides peer discovery (DNS seeds and fixed seeds). The node uses one
// primary outbound session plus an optional block-assist peer for parallel raw block download.
package p2p

import (
	"context"
	"net"
	"strconv"
	"sync"
	"time"

	"dogego/chain"
)

const dnsSeedLookupTimeout = 12 * time.Second

// ImmediateSeedAddresses returns chainparams fixed seeds with no DNS. First getheaders
// must not wait on seed lookups (MemeBlocks: dial as soon as any endpoint is known).
func ImmediateSeedAddresses(p chain.Params) []string {
	seen := make(map[string]struct{}, len(p.FixedPeers))
	out := make([]string, 0, len(p.FixedPeers))
	for _, fp := range p.FixedPeers {
		if fp == "" {
			continue
		}
		if _, ok := seen[fp]; ok {
			continue
		}
		seen[fp] = struct{}{}
		out = append(out, fp)
	}
	if len(out) > 1 {
		out = PreferIPv4FirstShuffle(out)
	}
	return out
}

// MergeHostPorts concatenates unique host:port lists in order (first wins).
func MergeHostPorts(parts ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, part := range parts {
		for _, a := range part {
			if a == "" {
				continue
			}
			if _, ok := seen[a]; ok {
				continue
			}
			seen[a] = struct{}{}
			out = append(out, a)
		}
	}
	return out
}

type dnsSeedResult struct {
	host  string
	addrs []string
	n     int
	err   error
}

func lookupDNSSeed(ctx context.Context, host, portStr string) dnsSeedResult {
	lookupCtx, cancel := context.WithTimeout(ctx, dnsSeedLookupTimeout)
	defer cancel()
	records, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	out := dnsSeedResult{host: host, err: err}
	if err != nil {
		return out
	}
	for _, ipa := range records {
		if ipa.IP == nil {
			continue
		}
		out.addrs = append(out.addrs, net.JoinHostPort(ipa.IP.String(), portStr))
		out.n++
	}
	return out
}

// DiscoverAddresses returns unique host:port candidates. Dynamic DNS seeds are
// queried in parallel and placed first (shuffled IPv4-first); fixed seeds from
// chainparamsseeds.h are appended as fallbacks.
func DiscoverAddresses(ctx context.Context, p chain.Params, log func(string)) []string {
	seen := make(map[string]struct{})
	var dnsOut []string
	addDNS := func(hostport string) {
		if hostport == "" {
			return
		}
		if _, ok := seen[hostport]; ok {
			return
		}
		seen[hostport] = struct{}{}
		dnsOut = append(dnsOut, hostport)
	}

	portStr := strconv.Itoa(p.Port)
	dnsFound := 0
	if n := len(p.DNSSeeds); n > 0 {
		var wg sync.WaitGroup
		results := make([]dnsSeedResult, n)
		wg.Add(n)
		for i, h := range p.DNSSeeds {
			go func(i int, h string) {
				defer wg.Done()
				results[i] = lookupDNSSeed(ctx, h, portStr)
			}(i, h)
		}
		wg.Wait()
		for _, r := range results {
			if r.err != nil {
				if log != nil {
					log("DNS seed " + r.host + ": " + r.err.Error())
				}
				continue
			}
			if r.n == 0 {
				if log != nil {
					log("DNS seed " + r.host + ": no A/AAAA records")
				}
				continue
			}
			for _, a := range r.addrs {
				addDNS(a)
			}
			dnsFound += r.n
			if log != nil {
				log("DNS seed " + r.host + ": " + strconv.Itoa(r.n) + " address(es)")
			}
		}
	}

	var fixedOut []string
	for _, fp := range p.FixedPeers {
		if fp == "" {
			continue
		}
		if _, ok := seen[fp]; ok {
			continue
		}
		seen[fp] = struct{}{}
		fixedOut = append(fixedOut, fp)
	}

	if log != nil {
		msg := "peer discovery: " + strconv.Itoa(dnsFound) + " from DNS, " + strconv.Itoa(len(p.FixedPeers)) + " fixed seeds (deduped total " + strconv.Itoa(len(dnsOut)+len(fixedOut)) + ")"
		if len(p.DNSSeeds) > 0 && dnsFound == 0 {
			msg += " - DNS seeds unreachable (seed.dogego.org, seed.thedogego.org, tseed.dogego.org, tseed.thedogego.org, and Core seeds such as seed.multidoge.org); fixed seeds from chainparamsseeds.h are sufficient"
		}
		log(msg)
	}

	// Dynamic DNS peers are dialed first; fixed seeds act as fallback.
	if len(dnsOut) > 1 {
		dnsOut = PreferIPv4FirstShuffle(dnsOut)
	}
	if len(fixedOut) > 1 {
		fixedOut = PreferIPv4FirstShuffle(fixedOut)
	}

	out := make([]string, 0, len(dnsOut)+len(fixedOut))
	out = append(out, dnsOut...)
	out = append(out, fixedOut...)
	return out
}
