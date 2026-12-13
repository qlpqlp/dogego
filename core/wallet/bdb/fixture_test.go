// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package bdb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFixtureWalletRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wallet.dat")
	kv := map[string][]byte{
		"alpha": []byte("one"),
		"beta":  []byte("two"),
	}
	if err := FixtureRoundTrip(path, kv); err != nil {
		t.Fatal(err)
	}
	if !IsBDBFile(path) {
		t.Fatal("expected bdb magic")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if raw[25] != btreeMeta {
		t.Fatalf("page type at byte 25 = %d, want %d", raw[25], btreeMeta)
	}
	if raw[28] == btreeMeta {
		t.Fatal("page type must not be read from byte 28 (that byte is the free-list page)")
	}
}
