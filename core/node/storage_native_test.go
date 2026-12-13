// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"

	"dogego/store"
)

func TestNativeStorageSummaryReportsRawblocksDuringIBD(t *testing.T) {
	dir := t.TempDir()
	raw, err := store.OpenRawBlockStoreWithOpts(dir, store.BlockStorageOpts{Layout: store.BlockLayoutBundled})
	if err != nil {
		t.Fatal(err)
	}
	body, h := store.TestMinimalBlock()
	if err := raw.Put(h, body); err != nil {
		t.Fatal(err)
	}
	if err := raw.Flush(); err != nil {
		t.Fatal(err)
	}
	fn := nativeStorageSummary(dir, func() *store.RawBlockStore { return raw }, nil, func() int64 { return 100 })
	sm := fn()
	v, ok := sm["rawblocks_bytes"].(int64)
	if !ok || v <= 0 {
		t.Fatalf("rawblocks_bytes=%v ok=%v want live blk*.dat size during IBD", sm["rawblocks_bytes"], ok)
	}
	total, _ := sm["chain_bytes_total"].(int64)
	if total < v {
		t.Fatalf("chain_bytes_total=%d < rawblocks_bytes=%d", total, v)
	}
}

func TestNativeStorageSummaryLateBoundRawStore(t *testing.T) {
	dir := t.TempDir()
	var raw *store.RawBlockStore
	fn := nativeStorageSummary(dir, func() *store.RawBlockStore { return raw }, nil, func() int64 { return 100 })
	sm := fn()
	if _, ok := sm["rawblocks_bytes"].(int64); !ok {
		t.Fatalf("rawblocks_bytes missing with nil store: %v", sm["rawblocks_bytes"])
	}
	opened, err := store.OpenRawBlockStoreWithOpts(dir, store.BlockStorageOpts{Layout: store.BlockLayoutBundled})
	if err != nil {
		t.Fatal(err)
	}
	body, h := store.TestMinimalBlock()
	if err := opened.Put(h, body); err != nil {
		t.Fatal(err)
	}
	if err := opened.Flush(); err != nil {
		t.Fatal(err)
	}
	raw = opened
	sm = fn()
	v, ok := sm["rawblocks_bytes"].(int64)
	if !ok || v <= 0 {
		t.Fatalf("late-bound rawblocks_bytes=%v ok=%v", sm["rawblocks_bytes"], ok)
	}
}
