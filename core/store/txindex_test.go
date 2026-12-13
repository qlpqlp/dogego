// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTxIndex_LookupInvalidTxid(t *testing.T) {
	dir := t.TempDir()
	ix, err := OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = ix.Lookup("abcd")
	if err == nil {
		t.Fatal("expected error for short txid")
	}
	if !strings.Contains(err.Error(), "64") {
		t.Fatalf("unexpected err: %v", err)
	}
	_, _, err = ix.Lookup(strings.Repeat("g", 64))
	if err == nil {
		t.Fatal("expected error for non-hex")
	}
}

func TestTxIndexStats(t *testing.T) {
	dir := t.TempDir()
	ix, err := OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	n, sz, err := ix.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || sz != 0 {
		t.Fatalf("empty got n=%d sz=%d", n, sz)
	}
	ix.adjustStats(1, 36)
	n, sz, err = ix.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || sz != 36 {
		t.Fatalf("got n=%d sz=%d", n, sz)
	}
	if cn, csz, cerr := ix.CachedStats(0); cerr != nil || cn != 1 || csz != 36 {
		t.Fatalf("cached got n=%d sz=%d err=%v", cn, csz, cerr)
	}
	ix.adjustStats(2, 100)
	if cn, csz, _ := ix.CachedStats(0); cn != 3 || csz != 136 {
		t.Fatalf("after delta got n=%d sz=%d", cn, csz)
	}
	ix.adjustStats(-1, -36)
	if cn, csz, _ := ix.CachedStats(0); cn != 2 || csz != 100 {
		t.Fatalf("after remove delta got n=%d sz=%d", cn, csz)
	}
}

// Test-only: CachedStats before any scan must return immediately (zeros) and
// never block the caller on the directory walk; the background scan fills it.
func TestTxIndexCachedStatsNonBlocking(t *testing.T) {
	dir := t.TempDir()
	ix, err := OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Counters live in the index database: CachedStats is instant (no directory walk)
	// and a leftover flat file under indexes/tx is not counted.
	name := strings.Repeat("b", 64)
	if err := os.WriteFile(filepath.Join(ix.RootDir(), name), make([]byte, 40), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, sz, err := ix.CachedStats(0); err != nil || n != 0 || sz != 0 {
		t.Fatalf("legacy file must not change counters: n=%d sz=%d err=%v", n, sz, err)
	}
	ix.adjustStats(1, 40)
	if n, sz, err := ix.CachedStats(0); err != nil || n != 1 || sz != 40 {
		t.Fatalf("after delta: n=%d sz=%d err=%v", n, sz, err)
	}
}
