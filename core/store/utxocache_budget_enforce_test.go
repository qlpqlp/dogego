// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import "testing"

// Test-only fixture: SetBudgetBytes must trim/flush an oversized working set so
// mempressure soft/hard tier changes actually reclaim live heap.
func TestSetBudgetBytesEnforcesWorkingSet(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := disk.ApplyParsedTxs(testChainTxs(t, 0, nil, 0, false), 0); err != nil {
		t.Fatal(err)
	}
	disk.lock()
	for i := 0; i < 20_000; i++ {
		var k [36]byte
		k[0] = byte(i)
		k[1] = byte(i >> 8)
		k[2] = byte(i >> 16)
		disk.coins[k] = utxoCoin{value: 1, height: 1, pkLen: 1, pk: [utxoInlineScript]byte{0x51}}
	}
	before := len(disk.coins)
	disk.unlock()
	if before < 20_000 {
		t.Fatalf("seeded %d coins", before)
	}
	// Tiny budget forces trim of the clean read-through coins.
	disk.SetBudgetBytes(1 << 20)
	after := disk.WorkingSetCoins()
	if after >= before {
		t.Fatalf("working set did not shrink after SetBudgetBytes: before=%d after=%d", before, after)
	}
	if disk.ApproxMemoryBytes() > disk.BudgetBytes() {
		t.Fatalf("approx %d still over budget %d", disk.ApproxMemoryBytes(), disk.BudgetBytes())
	}
}

func TestSetBudgetBytesKeepsWorkingSetDuringBulkReplay(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	disk.lock()
	for i := 0; i < 20_000; i++ {
		var k [36]byte
		k[0] = byte(i)
		k[1] = byte(i >> 8)
		k[2] = byte(i >> 16)
		disk.coins[k] = utxoCoin{value: 1, height: 1, pkLen: 1, pk: [utxoInlineScript]byte{0x51}}
	}
	before := len(disk.coins)
	disk.unlock()
	disk.BeginBulkReplay()
	disk.SetBudgetBytes(1 << 20)
	disk.TrimCleanWorkingSet()
	if got := disk.WorkingSetCoins(); got != before {
		t.Fatalf("bulk replay working set changed: before=%d after=%d", before, got)
	}
	if !disk.InBulkReplay() {
		t.Fatal("bulk replay should stay armed")
	}
	if err := disk.EndBulkReplay(); err != nil {
		t.Fatal(err)
	}
}

func TestTrimCleanWorkingSetKeepsDirty(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := disk.ApplyParsedTxs(testChainTxs(t, 0, nil, 0, false), 0); err != nil {
		t.Fatal(err)
	}
	disk.lock()
	var clean [36]byte
	clean[0] = 0xcd
	disk.coins[clean] = utxoCoin{value: 1, height: 1, pkLen: 1, pk: [utxoInlineScript]byte{0x51}}
	disk.budget = disk.approxMemoryBytesLocked() / 2
	if disk.budget < 1 {
		disk.budget = 1
	}
	disk.unlock()
	disk.TrimCleanWorkingSet()
	disk.lock()
	_, cleanLeft := disk.coins[clean]
	dirtyLeft := len(disk.coins) > 0
	disk.unlock()
	if cleanLeft {
		t.Fatal("clean read-through should be trimmed")
	}
	if !dirtyLeft {
		t.Fatal("dirty block outputs must remain")
	}
}
