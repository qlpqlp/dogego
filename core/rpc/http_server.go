// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"net/http"
	"time"
)

const (
	rpcReadHeaderTimeout = 10 * time.Second
	// rpcIdleTimeout is how long a keep-alive socket may sit between POSTs.
	// TCP keepalive (httptls) keeps the NAT mapping; this only reaps dead clients.
	rpcIdleTimeout = 15 * time.Minute
	// rpcReadTimeout bounds reading one request (headers + body) so slow-body
	// clients cannot pin goroutines. Longpoll waits happen after the read.
	rpcReadTimeout = 2 * time.Minute
)

// NewRPCServer is the HTTP server used for JSON-RPC (miners, exchanges, Core-compatible apps).
// WriteTimeout is left unset so BIP22 getblocktemplate longpoll (~60s) is never cut.
func NewRPCServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           refuseBrowserRequests(h),
		ReadHeaderTimeout: rpcReadHeaderTimeout,
		ReadTimeout:       rpcReadTimeout,
		IdleTimeout:       rpcIdleTimeout,
		MaxHeaderBytes:    1 << 20,
	}
}

// refuseBrowserRequests blocks CSRF and DNS rebinding against JSON-RPC. Browsers
// attach Origin (or Sec-Fetch-Site) to cross-origin and rebinding POSTs; RPC
// clients (dogecoin-cli, miners, curl, server SDKs) do not. RPC sends no CORS
// headers, so no legitimate browser page can use it anyway.
func refuseBrowserRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser requests are not accepted on JSON-RPC", http.StatusForbidden)
			return
		}
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "none":
		default:
			http.Error(w, "browser requests are not accepted on JSON-RPC", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clearRPCReadDeadline lifts ReadTimeout once the body is read so long waits
// (waitfornewblock, longpoll) are not cancelled by the server read deadline.
func clearRPCReadDeadline(w http.ResponseWriter) {
	if w == nil {
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
}

func setRPCKeepAliveHeaders(w http.ResponseWriter) {
	if w == nil {
		return
	}
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Keep-Alive", "timeout=900")
}
