// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package rpc

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestRefuseBrowserRequests(t *testing.T) {
	h := refuseBrowserRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	cases := []struct {
		name, origin, site string
		want               int
	}{
		{"cli", "", "", http.StatusOK},
		{"direct navigation", "", "none", http.StatusOK},
		{"csrf form", "https://evil.example", "", http.StatusForbidden},
		{"rebinding fetch", "", "same-origin", http.StatusForbidden},
		{"cross-site", "", "cross-site", http.StatusForbidden},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.site != "" {
			req.Header.Set("Sec-Fetch-Site", c.site)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: %d want %d", c.name, rec.Code, c.want)
		}
	}
}

func TestIPCounterBlockedAndBounded(t *testing.T) {
	c := newIPCounter(2)
	if c.blocked("a") {
		t.Fatal("fresh key blocked")
	}
	c.allow("a")
	c.allow("a")
	if !c.blocked("a") {
		t.Fatal("key at limit must be blocked before credentials are checked")
	}
	for i := 0; i < ipCounterMaxKeys+100; i++ {
		c.allow(string(rune(i + 1000)))
	}
	if n := len(c.wins); n > ipCounterMaxKeys {
		t.Fatalf("map grew to %d", n)
	}
}

func TestBackupDestProblem(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "wallet.json")
	if msg := backupDestProblem(`\\attacker\share\w.json`, src); msg == "" {
		t.Fatal("UNC path must be refused")
	}
	if msg := backupDestProblem("//attacker/share/w.json", src); msg == "" {
		t.Fatal("slash UNC path must be refused")
	}
	if msg := backupDestProblem(src, src); msg == "" {
		t.Fatal("backup onto the wallet itself must be refused")
	}
	if msg := backupDestProblem(dir, src); msg == "" {
		t.Fatal("directory destination must be refused")
	}
	if msg := backupDestProblem(filepath.Join(dir, "backup.json"), src); msg != "" {
		t.Fatalf("normal path refused: %s", msg)
	}
}

func TestTipWaiterBusyCap(t *testing.T) {
	tw := NewTipWaiter()
	tw.waiters.Store(maxTipWaiters)
	if _, _, busy := tw.waitUntil(func(int64, string) bool { return true }, 1); !busy {
		t.Fatal("waiter cap not enforced")
	}
	tw.waiters.Store(0)
	go tw.Notify(5, "ab")
	res, timedOut, busy := tw.waitUntil(func(h int64, _ string) bool { return h >= 5 }, 5)
	if busy || timedOut || res["height"] != int64(5) {
		t.Fatalf("notify wake: res=%v timedOut=%v busy=%v", res, timedOut, busy)
	}
}
