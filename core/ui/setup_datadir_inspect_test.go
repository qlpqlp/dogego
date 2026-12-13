// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInspectSetupDataDirReportsExistingData(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "mainnet")
	if err := os.MkdirAll(filepath.Join(main, "rawblocks"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Test-only fixture: the inspector only reads file sizes and names, so zeroed
	// header bytes and a marker file stand in for real chain data here.
	if err := os.WriteFile(filepath.Join(main, "headers.bin"), make([]byte, 3*80), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "rawblocks", "test-only-fixture"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "rawblocks_sync.json"), []byte(`{"next_probe_height":3,"contiguous_raw_height":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "blocks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blocks", "test-only-fixture"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	rep := inspectSetupDataDir(dir)
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatalf("inspect created entries: before %d after %d", len(before), len(after))
	}
	if !rep.Exists || !rep.CoreLayout {
		t.Fatalf("exists=%v core_layout=%v", rep.Exists, rep.CoreLayout)
	}
	if len(rep.Networks) != 2 {
		t.Fatalf("networks: %d", len(rep.Networks))
	}
	m, tn := rep.Networks[0], rep.Networks[1]
	if m.Network != "mainnet" || !m.HasAnyData || m.HeaderTip != 2 || m.BodyTip != 2 || !m.RawBlocks || m.Chainstate || m.Wallet {
		t.Fatalf("mainnet report: %+v", m)
	}
	if tn.Network != "testnet" || tn.HasAnyData {
		t.Fatalf("testnet report: %+v", tn)
	}
	if _, err := os.Stat(filepath.Join(dir, "testnet")); !os.IsNotExist(err) {
		t.Fatalf("inspect must not create testnet/: %v", err)
	}
}

func TestInspectSetupDataDirMissingFolder(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-created")
	rep := inspectSetupDataDir(missing)
	if rep.Exists || len(rep.Networks) != 0 {
		t.Fatalf("missing folder report: %+v", rep)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("inspect must not create the folder: %v", err)
	}
	if rep := inspectSetupDataDir("  "); rep.DataDir != "" || rep.Exists {
		t.Fatalf("empty datadir report: %+v", rep)
	}
}

func TestVerifyExistingSetupWalletPassphrase(t *testing.T) {
	dir := t.TempDir()
	if err := verifyExistingSetupWallet(dir, "testnet", ""); err != nil {
		t.Fatalf("no wallet yet should pass: %v", err)
	}
	if _, err := ensureSetupWallet(dir, "testnet"); err != nil {
		t.Fatal(err)
	}
	if err := verifyExistingSetupWallet(dir, "testnet", ""); err != nil {
		t.Fatalf("unencrypted wallet should pass: %v", err)
	}
	pass := "wizard-test-passphrase"
	if err := encryptSetupWallet(dir, "testnet", pass); err != nil {
		t.Fatal(err)
	}
	if err := verifyExistingSetupWallet(dir, "testnet", ""); err == nil {
		t.Fatal("encrypted wallet without passphrase should fail")
	}
	if err := verifyExistingSetupWallet(dir, "testnet", "wrong"); err == nil {
		t.Fatal("wrong passphrase should fail")
	}
	if err := verifyExistingSetupWallet(dir, "testnet", pass); err != nil {
		t.Fatalf("correct passphrase: %v", err)
	}
}
