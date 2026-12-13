// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"testing"

	"dogego/chain"
	"dogego/config"
	"dogego/wallet"
)

func TestApplySetupUACommentTipBeforeEncrypt(t *testing.T) {
	dir := t.TempDir()
	if _, err := ensureSetupWallet(dir, "testnet"); err != nil {
		t.Fatal(err)
	}
	on := true
	f := config.File{
		DataDir:  dir,
		Network:  "testnet",
		UACommentUseNodeTip: &on,
	}
	if err := applySetupUACommentTip(&f, ""); err != nil {
		t.Fatalf("apply before encrypt: %v", err)
	}
	if f.UACommentTipAddress == "" {
		t.Fatal("expected tip address in config")
	}
	pass := "wizard-uacomment-pass"
	if err := encryptSetupWallet(dir, "testnet", pass); err != nil {
		t.Fatal(err)
	}
	// Retry path: encryption is idempotent after a partial wizard failure.
	if err := encryptSetupWallet(dir, "testnet", pass); err != nil {
		t.Fatalf("encrypt retry: %v", err)
	}
}

func TestApplySetupUACommentTipAfterEncryptFails(t *testing.T) {
	dir := t.TempDir()
	if _, err := ensureSetupWallet(dir, "testnet"); err != nil {
		t.Fatal(err)
	}
	if err := encryptSetupWallet(dir, "testnet", "test-pass"); err != nil {
		t.Fatal(err)
	}
	on := true
	f := config.File{
		DataDir:             dir,
		Network:             "testnet",
		UACommentUseNodeTip: &on,
	}
	if err := applySetupUACommentTip(&f, ""); err == nil {
		t.Fatal("expected error applying node tip after wallet encryption without unlock")
	}
	if err := applySetupUACommentTip(&f, "test-pass"); err != nil {
		t.Fatalf("apply with passphrase: %v", err)
	}
	if f.UACommentTipAddress == "" {
		t.Fatal("expected tip after unlock")
	}
}

func TestResolveUACommentTipForConfig_encryptedWallet(t *testing.T) {
	dir := t.TempDir()
	if _, err := ensureSetupWallet(dir, "testnet"); err != nil {
		t.Fatal(err)
	}
	if err := encryptSetupWallet(dir, "testnet", "test-pass"); err != nil {
		t.Fatal(err)
	}
	on := true
	existing := config.File{UACommentTipAddress: "DTipExisting"}
	f := config.File{
		DataDir:             dir,
		Network:             "testnet",
		UACommentUseNodeTip: &on,
	}
	warn, err := resolveUACommentTipForConfig(&f, existing, nil)
	if err != nil {
		t.Fatalf("save should not fail: %v", err)
	}
	if f.UACommentTipAddress != "DTipExisting" {
		t.Fatalf("tip address: %q", f.UACommentTipAddress)
	}
	if warn == "" {
		t.Fatal("expected warning when wallet locked")
	}
}

func TestResolveUACommentTipUsesLiveWallet(t *testing.T) {
	dir := t.TempDir()
	wpath, err := ensureSetupWallet(dir, "testnet")
	if err != nil {
		t.Fatal(err)
	}
	net, err := chain.ParseNetwork("testnet")
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		t.Fatal(err)
	}
	live, err := wallet.LoadOrCreate(wpath, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	on := true
	f := config.File{
		DataDir:             dir,
		Network:             "testnet",
		UACommentUseNodeTip: &on,
	}
	warn, err := resolveUACommentTipForConfig(&f, config.File{}, live)
	if err != nil || warn != "" || !validMiningAddress(f.UACommentTipAddress, "testnet") {
		t.Fatalf("live tip %q warn %q err %v", f.UACommentTipAddress, warn, err)
	}
}
