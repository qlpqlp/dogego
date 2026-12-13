// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"os"
	"testing"

	"dogego/chain"
	"dogego/store"
)

func TestReindexChainstateWipesAndConsumesRequest(t *testing.T) {
	dir := t.TempDir()
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	genesis, err := chain.GenesisBlockRaw(params.Net)
	if err != nil {
		t.Fatal(err)
	}
	u, _, err := store.OpenUtxoCache(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.ApplyBlockRaw(genesis, 0); err != nil {
		t.Fatal(err)
	}
	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RequestReindexChainstate(dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{fundingScanFloorFile(dir), fundingScanUpFile(dir), fundingScanDoneFile(dir)} {
		if err := os.WriteFile(p, []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !armReindexChainstate(false, dir) {
		t.Fatal("request file should arm the reindex")
	}

	got, quarantined, err := LoadUtxoSnapshotAtStartup(store.UtxoSnapshotPath(dir), dir, nil, nil, params.Net)
	if err != nil {
		t.Fatal(err)
	}
	if !quarantined {
		t.Fatal("reindex must report quarantined so connect workers replay from genesis")
	}
	if got.TipHeight() != -1 || got.Count() != 0 {
		t.Fatalf("chainstate not wiped: tip=%d count=%d", got.TipHeight(), got.Count())
	}
	if ReindexChainstateRequested(dir) {
		t.Fatal("request file should be consumed after the wipe")
	}
	for _, p := range []string{fundingScanFloorFile(dir), fundingScanUpFile(dir), fundingScanDoneFile(dir)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("funding-scan marker %s should be cleared", p)
		}
	}
	if err := got.ApplyBlockRaw(genesis, 0); err != nil {
		t.Fatal(err)
	}
	if err := got.Close(); err != nil {
		t.Fatal(err)
	}

	// Next start without a request resumes the rebuilt chainstate instead of wiping again.
	if armReindexChainstate(false, dir) {
		t.Fatal("no request: reindex must not arm")
	}
	again, quarantined, err := LoadUtxoSnapshotAtStartup(store.UtxoSnapshotPath(dir), dir, nil, nil, params.Net)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if quarantined || again.TipHeight() != 0 {
		t.Fatalf("resume: quarantined=%v tip=%d want tip 0", quarantined, again.TipHeight())
	}
}
