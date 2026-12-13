// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"path/filepath"
	"strings"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestTruncateChainToHeightRefuseBelowContiguousBodies(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	const tip int64 = 64
	appendFakeHeadersMonolith(t, j, g80[:], tip)
	bs := NewBlockStoreCtx(j, nil, p, nil, nil, nil)
	bs.contiguousTip = tip
	err = TruncateChainToHeight(j, nil, bs, 8)
	if err == nil || !strings.Contains(err.Error(), "refuse") {
		t.Fatalf("err=%v want refuse below contiguous bodies", err)
	}
	if got, _ := j.TipHeight(); got != tip {
		t.Fatalf("tip=%d want %d", got, tip)
	}
}

func TestTruncateChainToHeightAllowsNearTipRewindWithBodies(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	const tip int64 = 64
	appendFakeHeadersMonolith(t, j, g80[:], tip)
	bs := NewBlockStoreCtx(j, nil, p, nil, nil, nil)
	bs.contiguousTip = tip
	// Near-tip rewind (tip - 1) must be allowed for reorg or corrupt tip block repair.
	err = TruncateChainToHeight(j, nil, bs, tip-1)
	if err != nil {
		t.Fatalf("unexpected err on near-tip rewind: %v", err)
	}
	if got, _ := j.TipHeight(); got != tip-1 {
		t.Fatalf("tip=%d want %d", got, tip-1)
	}
}
