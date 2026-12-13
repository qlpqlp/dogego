// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"net/http"
	"sync"
	"time"
)

const (
	defaultAuthFailsPerMinute = 30
	rateLimitWindow           = 60 * time.Second
)

// RPCLimits configures optional per-IP JSON-RPC rate limits (0 = disabled).
type RPCLimits struct {
	// RequestsPerMinute caps total POST requests per client IP per minute (0 = off).
	RequestsPerMinute int
	// AuthFailsPerMinute caps failed HTTP Basic attempts per IP per minute (0 = default when auth on).
	AuthFailsPerMinute int
}

func (l RPCLimits) authFailCap(authEnabled bool) int {
	if !authEnabled {
		return 0
	}
	if l.AuthFailsPerMinute < 0 {
		return 0
	}
	if l.AuthFailsPerMinute > 0 {
		return l.AuthFailsPerMinute
	}
	return defaultAuthFailsPerMinute
}

type ipCounter struct {
	mu    sync.Mutex
	wins  map[string][]time.Time
	limit int
}

func newIPCounter(limit int) *ipCounter {
	if limit <= 0 {
		return nil
	}
	return &ipCounter{wins: make(map[string][]time.Time), limit: limit}
}

const ipCounterMaxKeys = 8192

func liveSlots(slots []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for _, t := range slots {
		if t.After(cutoff) {
			slots[i] = t
			i++
		}
	}
	return slots[:i]
}

func (c *ipCounter) allow(key string) bool {
	if c == nil || c.limit <= 0 {
		return true
	}
	now := time.Now()
	cutoff := now.Add(-rateLimitWindow)
	c.mu.Lock()
	defer c.mu.Unlock()
	slots := liveSlots(c.wins[key], cutoff)
	if len(slots) >= c.limit {
		c.wins[key] = slots
		return false
	}
	if _, ok := c.wins[key]; !ok && len(c.wins) >= ipCounterMaxKeys {
		c.pruneLocked(cutoff)
	}
	c.wins[key] = append(slots, now)
	return true
}

// blocked reports whether key is at its limit without recording a new event.
func (c *ipCounter) blocked(key string) bool {
	if c == nil || c.limit <= 0 {
		return false
	}
	cutoff := time.Now().Add(-rateLimitWindow)
	c.mu.Lock()
	defer c.mu.Unlock()
	slots, ok := c.wins[key]
	if !ok {
		return false
	}
	slots = liveSlots(slots, cutoff)
	if len(slots) == 0 {
		delete(c.wins, key)
		return false
	}
	c.wins[key] = slots
	return len(slots) >= c.limit
}

func (c *ipCounter) pruneLocked(cutoff time.Time) {
	for k, slots := range c.wins {
		if slots = liveSlots(slots, cutoff); len(slots) == 0 {
			delete(c.wins, k)
		} else {
			c.wins[k] = slots
		}
	}
	// Still full: drop arbitrary keys so an address flood cannot grow memory.
	for k := range c.wins {
		if len(c.wins) < ipCounterMaxKeys {
			break
		}
		delete(c.wins, k)
	}
}

func rateLimitKey(r *http.Request) string {
	ip := clientIP(r)
	if ip == nil {
		return r.RemoteAddr
	}
	return ip.String()
}

func writeRateLimited(w http.ResponseWriter) {
	http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
}

// wrapRPCLimits applies per-IP request and failed-auth limits before the handler runs.
func wrapRPCLimits(limits RPCLimits, auth *RPCAuth, next http.Handler) http.Handler {
	reqLim := newIPCounter(limits.RequestsPerMinute)
	authEnabled := auth != nil && auth.enabled()
	failLim := newIPCounter(limits.authFailCap(authEnabled))
	if reqLim == nil && failLim == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := rateLimitKey(r)
		allowListed := auth != nil && auth.Allow != nil && auth.Allow.Permits(clientIP(r))
		if reqLim != nil && !allowListed && !reqLim.allow(ip) {
			writeRateLimited(w)
			return
		}
		if authEnabled && failLim != nil {
			// Over the failure cap: refuse before checking credentials so guessing stops.
			if failLim.blocked(ip) {
				writeRateLimited(w)
				return
			}
			if !rpcAuthOK(auth, r) {
				RecordRPCAuthFailure()
				if !failLim.allow(ip) {
					writeRateLimited(w)
					return
				}
				writeWWWAuthenticate(w)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
