// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"testing"

	"dogego/pow"
	"dogego/store"
)

func TestBlockFilterSyncedHeight(t *testing.T) {
	rawBlk, id := store.TestMinimalBlock()
	dir := t.TempDir()
	raw, _ := store.OpenRawBlockStore(dir)
	ix, _ := store.OpenTxIndex(dir)
	fx, _ := store.OpenBlockFilterIndex(dir)
	_ = raw.Put(id, rawBlk)
	_ = ix.IndexBlock(id, rawBlk)
	if err := IndexBasicBlockFilter(fx, id, rawBlk, nil, raw, ix); err != nil {
		t.Fatal(err)
	}
	h80 := rawBlk[:80]
	j := &memJournal{tip: 0, count: 1, hdrs: [][]byte{append([]byte(nil), h80...)}}
	if BlockFilterSyncedHeight(j, 0, fx) != 0 {
		t.Fatal("expected height 0 synced")
	}
	if BlockFilterSyncedHeight(j, 0, nil) != -1 {
		t.Fatal("nil index")
	}
}

func TestBlockFilterSyncedHeightFindsPrefixWithoutWalking(t *testing.T) {
	rawBlk, id := store.TestMinimalBlock()
	dir := t.TempDir()
	raw, _ := store.OpenRawBlockStore(dir)
	ix, _ := store.OpenTxIndex(dir)
	fx, _ := store.OpenBlockFilterIndex(dir)
	if err := raw.Put(id, rawBlk); err != nil {
		t.Fatal(err)
	}
	if err := IndexBasicBlockFilter(fx, id, rawBlk, nil, raw, ix); err != nil {
		t.Fatal(err)
	}
	h0 := append([]byte(nil), rawBlk[:80]...)
	hdrs := [][]byte{h0}
	prev := h0
	for i := 0; i < 6; i++ {
		h := append([]byte(nil), prev...)
		sum := pow.BlockHashLE(prev)
		copy(h[4:36], sum[:])
		h[76] ^= byte(i + 1)
		hdrs = append(hdrs, h)
		prev = h
	}
	j := &memJournal{tip: int64(len(hdrs) - 1), count: int64(len(hdrs)), hdrs: hdrs}
	filterSyncCache.mu.Lock()
	filterSyncCache.ok = false
	filterSyncCache.mu.Unlock()
	if got := BlockFilterSyncedHeight(j, j.tip, fx); got != 0 {
		t.Fatalf("synced height %d want 0", got)
	}
}
