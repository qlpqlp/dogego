// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickOptionsFromRequest(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "wallet.dat")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := func() string { return dir }

	if _, err := pickOptionsFromRequest(pickRequest{Kind: "nope"}, dataDir); err == nil {
		t.Fatal("expected error for unknown kind")
	}

	opts, err := pickOptionsFromRequest(pickRequest{Kind: "FILE", Start: "datadir", FilterName: "Core wallet", FilterPattern: "wallet.dat;*.dat"}, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Kind != pickFile {
		t.Fatalf("kind = %q", opts.Kind)
	}
	if opts.Title != "Choose a file" {
		t.Fatalf("default title = %q", opts.Title)
	}
	if opts.StartDir != dir {
		t.Fatalf("datadir sentinel: start = %q want %q", opts.StartDir, dir)
	}
	if opts.FilterName != "Core wallet" || opts.FilterPattern != "wallet.dat;*.dat" {
		t.Fatalf("filter not preserved: %+v", opts)
	}

	opts, err = pickOptionsFromRequest(pickRequest{Kind: "folder", Start: file, Title: strings.Repeat("t", 300)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if opts.StartDir != dir {
		t.Fatalf("file start should resolve to parent: %q", opts.StartDir)
	}
	if len(opts.Title) != 120 {
		t.Fatalf("title should be capped at 120, got %d", len(opts.Title))
	}

	opts, err = pickOptionsFromRequest(pickRequest{Kind: "folder", Start: "datadir"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if opts.StartDir != "" {
		t.Fatalf("nil dataDir should yield empty start, got %q", opts.StartDir)
	}
}

func TestExistingDirOrParent(t *testing.T) {
	dir := t.TempDir()
	if got := existingDirOrParent(""); got != "" {
		t.Fatalf("empty -> %q", got)
	}
	if got := existingDirOrParent(dir); got != dir {
		t.Fatalf("dir -> %q", got)
	}
	missing := filepath.Join(dir, "not-yet-created")
	if got := existingDirOrParent(missing); got != dir {
		t.Fatalf("missing child should fall back to parent: %q", got)
	}
	deep := filepath.Join(dir, "a", "b", "c")
	if got := existingDirOrParent(deep); got != "" {
		t.Fatalf("deep missing path should yield empty, got %q", got)
	}
}

func TestPickRouteGating(t *testing.T) {
	mux := http.NewServeMux()
	registerPickRoutes(mux, func() string { return "" })

	// GET availability probe is open to any client and never opens a dialog.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/pick", nil)
	req.RemoteAddr = "10.0.0.9:1234"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "available") {
		t.Fatalf("GET: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// POST from a non-loopback client must be refused before any dialog work.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/pick", strings.NewReader(`{"kind":"folder"}`))
	req.RemoteAddr = "10.0.0.9:1234"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST non-loopback: code=%d", rec.Code)
	}

	// Loopback with a bad kind is rejected with 400 before touching the platform dialog.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/pick", strings.NewReader(`{"kind":"bogus"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST bad kind: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// While a dialog is open, a second request is turned away with 409.
	pickMu.Lock()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/pick", strings.NewReader(`{"kind":"folder"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	mux.ServeHTTP(rec, req)
	pickMu.Unlock()
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST while busy: code=%d", rec.Code)
	}
}
