// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"fmt"
	"sync"
	"time"

	"dogego/chain"
)

const versionBitsLastOldBlockVersion = 4

// Recompute at most every 30s (or when tip jumps by >1024). Exact tip equality
// invalidated the cache on every IBD header and re-ran BIP9 walks on each
// getmininginfo / getnetworkinfo / getblockchaininfo.
const (
	warnCacheTTL       = 30 * time.Second
	warnCacheTipSlack  = int64(1024)
)

var (
	warnCacheMu   sync.Mutex
	warnCacheNet  chain.Network
	warnCacheTip  int64
	warnCacheOut  []string
	warnCacheOK   bool
	warnCacheWhen time.Time
)

func cachedChainWarnings(net chain.Network, tip int64) ([]string, bool) {
	warnCacheMu.Lock()
	defer warnCacheMu.Unlock()
	if !warnCacheOK || warnCacheNet != net {
		return nil, false
	}
	if tip-warnCacheTip > warnCacheTipSlack || warnCacheTip-tip > warnCacheTipSlack {
		return nil, false
	}
	if time.Since(warnCacheWhen) > warnCacheTTL {
		return nil, false
	}
	if warnCacheOut == nil {
		return nil, true
	}
	out := make([]string, len(warnCacheOut))
	copy(out, warnCacheOut)
	return out, true
}

func storeChainWarnings(net chain.Network, tip int64, out []string) {
	warnCacheMu.Lock()
	warnCacheNet = net
	warnCacheTip = tip
	warnCacheOK = true
	warnCacheWhen = time.Now()
	if out == nil {
		warnCacheOut = nil
	} else {
		warnCacheOut = append([]string(nil), out...)
	}
	warnCacheMu.Unlock()
}

// ChainWarnings returns Core-style operational warnings from the header chain (version bits, unexpected versions).
func ChainWarnings(j HeaderChain, net chain.Network) []string {
	if j == nil {
		return nil
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return nil
	}
	if tip > 50_000 {
		if out, ok := cachedChainWarnings(net, tip); ok {
			return out
		}
	}
	var out []string
	out = append(out, unknownVersionBitWarnings(j, net, tip)...)
	out = append(out, unexpectedBlockVersionWarning(j, net, tip)...)
	if tip > 50_000 {
		storeChainWarnings(net, tip, out)
	}
	return out
}

func unknownVersionBitWarnings(j HeaderChain, net chain.Network, tip int64) []string {
	h80, err := j.ReadHeaderAt(tip)
	if err != nil {
		return nil
	}
	ver := headerVersion(h80)
	known := knownDeploymentBits(net)
	var out []string
	for bit := 0; bit < 32; bit++ {
		mask := uint32(1) << uint(bit)
		if !deploymentSignaled(ver, mask) {
			continue
		}
		if known[bit] {
			continue
		}
		out = append(out, fmt.Sprintf("unknown new rules activated (versionbit %d)", bit))
	}
	return out
}

func knownDeploymentBits(net chain.Network) map[int]bool {
	p := BIP9ParamsForNetwork(net)
	m := make(map[int]bool, len(p.Deployments))
	for _, d := range p.Deployments {
		m[d.Bit] = true
	}
	return m
}

func unexpectedBlockVersionWarning(j HeaderChain, net chain.Network, tip int64) []string {
	// Compute expected tip version once. Calling ComputeBlockVersion per height
	// re-ran BIP9 evaluation ~100× and stalled getnetworkinfo / getmininginfo
	// under IBD (each EvaluateBIP9AtTip walks deployment periods).
	var tipPrev int64
	if tip > 0 {
		tipPrev = tip - 1
	}
	expTip := ComputeBlockVersion(j, net, tipPrev)
	nUnexpected := 0
	for i := 0; i < 100; i++ {
		h := tip - int64(i)
		if h < 0 {
			break
		}
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			break
		}
		ver := headerVersion(h80)
		if BlockBaseVersion(ver) <= versionBitsLastOldBlockVersion {
			continue
		}
		if int32(ver)&^int32(expTip) != 0 {
			nUnexpected++
		}
	}
	if nUnexpected == 0 {
		return nil
	}
	msg := fmt.Sprintf("%d of last 100 blocks have unexpected version", nUnexpected)
	if nUnexpected > 50 {
		return []string{msg + "; possible unknown rules in effect"}
	}
	return []string{msg}
}
