// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dogego/chain"
	"dogego/wallet/twofa"
)

func TestUnlockWith2FA(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := w.Unlock("hunter2", 0); err != nil {
		t.Fatal(err)
	}
	g, err := w.TwoFactor()
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := g.BeginEnroll("DogeGo", "test")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := twofa.CodeAt(secret, twofa.Step(time.Now()))
	if _, err := g.ConfirmEnroll(code, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "wallet_2fa.json")); err != nil {
		t.Fatalf("sidecar: %v", err)
	}
	if err := w.Lock(); err != nil {
		t.Fatal(err)
	}

	if err := w.Unlock("hunter2", 0); !errors.Is(err, twofa.ErrRequired) {
		t.Fatalf("no code: %v", err)
	}
	if err := w.UnlockWith2FA("hunter2", "000000", 0); !errors.Is(err, ErrUnlock2FAFailed) {
		t.Fatalf("bad code: %v", err)
	}
	code, _ = twofa.CodeAt(secret, twofa.Step(time.Now()))
	if err := w.UnlockWith2FA("wrong", code, 0); !errors.Is(err, ErrUnlock2FAFailed) {
		t.Fatalf("bad passphrase: %v", err)
	}
	if err := w.UnlockWith2FA("hunter2", code, 0); err != nil {
		t.Fatalf("good unlock: %v", err)
	}
	if !w.IsUnlocked() {
		t.Fatal("not unlocked")
	}
	if err := w.Lock(); err != nil {
		t.Fatal(err)
	}
	if err := w.UnlockWith2FA("hunter2", code, 0); !errors.Is(err, ErrUnlock2FAFailed) {
		t.Fatalf("replayed code: %v", err)
	}
	w.Close()

	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "wallet_2fa.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	w2, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Close)
	if err := w2.Unlock("hunter2", 0); err == nil {
		t.Fatal("corrupt 2FA sidecar must fail closed")
	}
}
