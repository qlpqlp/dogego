// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func guardStatus(t *testing.T, method, host, origin, fetchSite string) int {
	t.Helper()
	h := requestGuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(method, "http://"+host+"/api/rpc", nil)
	req.Host = host
	req.RemoteAddr = "127.0.0.1:50000"
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if fetchSite != "" {
		req.Header.Set("Sec-Fetch-Site", fetchSite)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestRequestGuardBlocksCrossOriginWrites(t *testing.T) {
	if c := guardStatus(t, http.MethodPost, "127.0.0.1:2013", "http://127.0.0.1:2013", ""); c != http.StatusNoContent {
		t.Fatalf("same-origin POST: %d", c)
	}
	if c := guardStatus(t, http.MethodPost, "127.0.0.1:2013", "", ""); c != http.StatusNoContent {
		t.Fatalf("non-browser POST: %d", c)
	}
	if c := guardStatus(t, http.MethodPost, "127.0.0.1:2013", "https://evil.example", ""); c != http.StatusForbidden {
		t.Fatalf("cross-origin POST: %d", c)
	}
	if c := guardStatus(t, http.MethodPost, "127.0.0.1:2013", "null", ""); c != http.StatusForbidden {
		t.Fatalf("null origin POST: %d", c)
	}
	if c := guardStatus(t, http.MethodPost, "127.0.0.1:2013", "", "cross-site"); c != http.StatusForbidden {
		t.Fatalf("Sec-Fetch-Site cross-site POST: %d", c)
	}
	if c := guardStatus(t, http.MethodGet, "127.0.0.1:2013", "https://evil.example", ""); c != http.StatusNoContent {
		t.Fatalf("GET must pass the CSRF check: %d", c)
	}
}

func TestRequestGuardBlocksDNSRebindingHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1:2013", "localhost:2013", "[::1]:2013", "mypc:2013", "dogebox.local", "node.lan"} {
		if c := guardStatus(t, http.MethodGet, host, "", ""); c != http.StatusNoContent {
			t.Errorf("%s: %d", host, c)
		}
	}
	if c := guardStatus(t, http.MethodGet, "attacker.example.com:2013", "", ""); c != http.StatusForbidden {
		t.Fatalf("public DNS name on loopback trust: %d", c)
	}
}

func TestRequestGuardAllowedHostsEnv(t *testing.T) {
	t.Setenv("DOGEGO_WEB_ALLOWED_HOSTS", "node.example.com")
	if c := guardStatus(t, http.MethodGet, "node.example.com", "", ""); c != http.StatusNoContent {
		t.Fatalf("listed host: %d", c)
	}
}
