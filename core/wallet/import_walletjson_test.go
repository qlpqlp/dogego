// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"os"
	"path/filepath"
	"testing"

	"dogego/chain"
)

func TestMergeWalletJSONAddsKeyAndProbe(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dstPath := filepath.Join(dir, "dst", "wallet.json")
	srcPath := filepath.Join(dir, "src", "wallet.json")
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o700); err != nil {
		t.Fatal(err)
	}
	dst, err := LoadOrCreate(dstPath, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dst.Close)
	src, err := LoadOrCreate(srcPath, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	srcAddr := src.Address()
	src.Close()

	probe, err := ProbeWalletJSON(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	if probe.Encrypted || probe.NeedsPassphrase {
		t.Fatalf("probe %+v", probe)
	}
	if _, err := dst.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := dst.Unlock("hunter2", 120); err != nil {
		t.Fatal(err)
	}
	merged, err := MergeWalletJSON(dst, srcPath, "", p.PrivKeyWIFVersion)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Keys < 1 {
		t.Fatalf("keys %d", merged.Keys)
	}
	if err := dst.Lock(); err != nil {
		t.Fatal(err)
	}
	if dst.IsUnlocked() {
		t.Fatal("locked")
	}
	found := false
	for _, row := range dst.ListAddressEntries(p.PubkeyHashAddrID, p.ScriptHashAddrID) {
		if row.Address == srcAddr {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("source address missing after lock")
	}
	if _, err := MergeWalletJSON(dst, dstPath, "hunter2", p.PrivKeyWIFVersion); err == nil {
		t.Fatal("importing the live wallet.json must be refused")
	}
}
