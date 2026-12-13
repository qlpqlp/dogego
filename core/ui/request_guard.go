// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package ui

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"dogego/applog"
)

// requestGuardMiddleware blocks browser-driven attacks against the dashboard:
//
//   - DNS rebinding: requests that are trusted as local (isLoopback) must carry a
//     Host that a public DNS name cannot rebind to (IP literal, localhost, single
//     label, .local/.lan/.home.arpa/.internal, or DOGEGO_WEB_ALLOWED_HOSTS).
//   - CSRF: state-changing requests must not come from another origin. Browsers
//     always send Origin (or Sec-Fetch-Site) on cross-origin POST; non-browser
//     clients (curl, scripts) send neither and are unaffected.
func requestGuardMiddleware(next http.Handler) http.Handler {
	extra := parseAllowedHosts(os.Getenv("DOGEGO_WEB_ALLOWED_HOSTS"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLoopback(r) && !hostAllowedForLocalTrust(r.Host, extra) {
			noteRejectedHost(r.Host)
			http.Error(w, "forbidden host (set DOGEGO_WEB_ALLOWED_HOSTS to allow it)", http.StatusForbidden)
			return
		}
		if !safeMethod(r.Method) && !sameOriginRequest(r, extra) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func sameOriginRequest(r *http.Request, extra map[string]struct{}) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if origin == "null" {
			return false
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return false
		}
		if strings.EqualFold(u.Host, r.Host) {
			return true
		}
		// Reverse proxies may rewrite Host; operator-listed names are trusted origins.
		_, ok := extra[strings.ToLower(u.Hostname())]
		return ok
	}
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "cross-site", "same-site":
		return false
	}
	return true
}

func parseAllowedHosts(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, h := range strings.Split(s, ",") {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			out[h] = struct{}{}
		}
	}
	return out
}

func hostAllowedForLocalTrust(hostport string, extra map[string]struct{}) bool {
	host := strings.ToLower(strings.TrimSpace(hostport))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if host == "" {
		return false
	}
	if _, ok := extra[host]; ok {
		return true
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, suf := range []string{".localhost", ".local", ".lan", ".home.arpa", ".internal"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

const maxRejectedHostLogs = 32

var (
	rejectedHostMu   sync.Mutex
	rejectedHostSeen = map[string]struct{}{}
)

func noteRejectedHost(host string) {
	if len(host) > 128 {
		host = host[:128]
	}
	rejectedHostMu.Lock()
	_, seen := rejectedHostSeen[host]
	full := len(rejectedHostSeen) >= maxRejectedHostLogs
	if !seen && !full {
		rejectedHostSeen[host] = struct{}{}
	}
	rejectedHostMu.Unlock()
	if seen || full {
		return
	}
	applog.Warn("ui", fmt.Sprintf("refused local dashboard request for Host %q (possible DNS rebinding). If this is your own reverse proxy name, add it to DOGEGO_WEB_ALLOWED_HOSTS", host))
}
