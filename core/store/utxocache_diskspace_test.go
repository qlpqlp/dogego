// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"errors"
	"testing"
)

func TestFlushRefusedOnFullDiskKeepsDirtyCoins(t *testing.T) {
	dir := t.TempDir()
	disk, _, err := OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	gen := testChainTxs(t, 0, nil, 0, false)
	if err := disk.ApplyParsedTxs(gen, 0); err != nil {
		t.Fatal(err)
	}
	orig := volumeFreeBytes
	volumeFreeBytes = func(string) (uint64, error) { return 1 << 20, nil }
	if err := disk.Flush(); !errors.Is(err, ErrChainstateDiskFull) {
		volumeFreeBytes = orig
		t.Fatalf("flush on full disk got %v", err)
	}
	if err := disk.Close(); !errors.Is(err, ErrChainstateDiskFull) {
		volumeFreeBytes = orig
		t.Fatalf("close on full disk got %v", err)
	}
	volumeFreeBytes = orig

	reopened, _, err := OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatalf("reopen after refused flush: %v", err)
	}
	defer reopened.Close()
	if reopened.TipHeight() >= 0 {
		t.Fatalf("refused flush must not move the durable tip, got %d", reopened.TipHeight())
	}
	if _, ok := reopened.LookupOutpoint(gen[0].TxHash(), 0); ok {
		t.Fatal("refused flush wrote coins")
	}
	if err := reopened.ApplyParsedTxs(gen, 0); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Flush(); err != nil {
		t.Fatalf("flush with space: %v", err)
	}
	if reopened.TipHeight() != 0 {
		t.Fatalf("tip %d want 0", reopened.TipHeight())
	}
}
