// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"testing"
	"time"

	"dogego/store"
)

func TestOnUtxoSnapshotAsyncDoneAdvancesManifestOnlyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	utxo, _, err := store.OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = utxo.Close() })
	utxo.SetTipHeightForTest(100)
	if err := utxo.Flush(); err != nil {
		t.Fatal(err)
	}
	durable := durableUtxoTipHeight(utxo)
	if durable < 0 {
		t.Fatal("expected durable tip after flush")
	}

	// Optimistic / stale manifest above durable tip.
	if err := store.SaveChainActiveManifest(dir, store.ChainActiveManifest{
		UtxoTipHeight:       durable + 5000,
		ContiguousRawHeight: durable + 5000,
	}); err != nil {
		t.Fatal(err)
	}

	onUtxoSnapshotAsyncDone(nil, utxo, dir, errors.New("flush failed for test"))
	m, err := store.LoadChainActiveManifest(dir)
	if err != nil || m == nil {
		t.Fatalf("manifest: %v", err)
	}
	if m.UtxoTipHeight != durable+5000 {
		t.Fatalf("failed flush must not rewrite manifest; got %d", m.UtxoTipHeight)
	}

	onUtxoSnapshotAsyncDone(nil, utxo, dir, nil)
	m, err = store.LoadChainActiveManifest(dir)
	if err != nil || m == nil {
		t.Fatalf("manifest after success: %v", err)
	}
	if m.UtxoTipHeight != durable {
		t.Fatalf("success must clamp manifest to durable tip %d; got %d", durable, m.UtxoTipHeight)
	}
}

func TestClampChainActiveManifestToDurableTip(t *testing.T) {
	dir := t.TempDir()
	utxo, _, err := store.OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = utxo.Close() })
	utxo.SetTipHeightForTest(50)
	if err := utxo.Flush(); err != nil {
		t.Fatal(err)
	}
	durable := durableUtxoTipHeight(utxo)
	if err := store.SaveChainActiveManifest(dir, store.ChainActiveManifest{
		UtxoTipHeight:       9_999_999,
		ContiguousRawHeight: 9_999_999,
	}); err != nil {
		t.Fatal(err)
	}
	ClampChainActiveManifestToDurableTip(nil, utxo, dir)
	m, err := store.LoadChainActiveManifest(dir)
	if err != nil || m == nil {
		t.Fatal(err)
	}
	if m.UtxoTipHeight != durable {
		t.Fatalf("clamped tip=%d want %d", m.UtxoTipHeight, durable)
	}
}

func TestMaybeSaveIBDUtxoSnapshotDeepLagStillFlushesByAge(t *testing.T) {
	dir := t.TempDir()
	utxo, _, err := store.OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = utxo.Close() })
	utxo.SetTipHeightForTest(10_000)

	ibdUtxoSnapshotSave.mu.Lock()
	ibdUtxoSnapshotSave.lastSavedHeight = 100
	ibdUtxoSnapshotSave.lastSavedAt = time.Now().Add(-utxoFlushMaxAgeDeep - time.Minute)
	ibdUtxoSnapshotSave.lastStartedAt = time.Time{}
	ibdUtxoSnapshotSave.mu.Unlock()

	bs := &BlockStoreCtx{Utxo: utxo}
	// Contiguous far ahead: deep connect lag + BodiesAligned.
	bs.SoftSeedContiguousFromCheckpoint(200_000)

	MaybeSaveIBDUtxoSnapshot(bs, utxo, dir, 10_000)
	ibdUtxoSnapshotSave.mu.Lock()
	started := !ibdUtxoSnapshotSave.lastStartedAt.IsZero()
	ibdUtxoSnapshotSave.mu.Unlock()
	if !started && !store.UtxoSnapshotSaveInFlight() {
		t.Fatal("deep-lag age flush should start an async snapshot")
	}
	deadline := time.Now().Add(5 * time.Second)
	for store.UtxoSnapshotSaveInFlight() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
}
