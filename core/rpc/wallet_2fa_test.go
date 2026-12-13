// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"dogego/wallet/twofa"
	"dogego/wire"
)

func enrolledTestGuard(t *testing.T) (*twofa.Guard, string) {
	t.Helper()
	g, err := twofa.Load(filepath.Join(t.TempDir(), "wallet_2fa.json"))
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := g.BeginEnroll("DogeGo", "test")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := twofa.CodeAt(secret, twofa.Step(time.Now()))
	if _, err := g.ConfirmEnroll(code, 1000*1e8); err != nil {
		t.Fatal(err)
	}
	return g, secret
}

// Test-only P2PKH output scripts; the tx is never signed or broadcast.
func testPayTx(values ...int64) *wire.Tx {
	tx := &wire.Tx{Version: 1}
	for i, v := range values {
		spk := append([]byte{0x76, 0xa9, 0x14}, make([]byte, 20)...)
		spk[3] = byte(i + 1)
		spk = append(spk, 0x88, 0xac)
		tx.Vout = append(tx.Vout, wire.TxOut{Value: v, PkScript: spk})
	}
	return tx
}

func TestWallet2FASpendCheckThreshold(t *testing.T) {
	g, secret := enrolledTestGuard(t)
	paths := &DataPaths{Wallet2FA: func() (*twofa.Guard, error) { return g, nil }}

	if code, msg := rpcWallet2FASpendCheck(paths, testPayTx(1000*1e8)); code != 0 {
		t.Fatalf("at threshold refused: %d %s", code, msg)
	}
	if code, _ := rpcWallet2FASpendCheck(paths, testPayTx(600*1e8, 400*1e8+1)); code != -13 {
		t.Fatalf("above threshold code=%d want -13", code)
	}
	if code, _ := rpcWallet2FAKeyExportCheck(paths, "dumpprivkey"); code != -13 {
		t.Fatalf("dumpprivkey code=%d want -13", code)
	}

	codeJ, _ := json.Marshal(mustCodeNow(t, secret))
	if _, code, msg := execDogegoWalletOTP(paths, []json.RawMessage{codeJ}); code != 0 {
		t.Fatalf("dogego_walletotp: %d %s", code, msg)
	}
	if code, msg := rpcWallet2FASpendCheck(paths, testPayTx(5000*1e8)); code != 0 {
		t.Fatalf("approved send refused: %d %s", code, msg)
	}
	if code, _ := rpcWallet2FASpendCheck(paths, testPayTx(5000*1e8)); code != -13 {
		t.Fatalf("approval reused for a second send: code=%d want -13", code)
	}
	if _, code, _ := execDogegoWalletOTP(paths, []json.RawMessage{codeJ}); code != -14 {
		t.Fatalf("replayed otp code=%d want -14", code)
	}
}

func TestWallet2FASpendCheckOffWithoutGuard(t *testing.T) {
	if code, _ := rpcWallet2FASpendCheck(&DataPaths{}, testPayTx(1e15)); code != 0 {
		t.Fatalf("no guard code=%d", code)
	}
}

func TestWalletPassphraseThirdArgOTP(t *testing.T) {
	var gotCode string
	paths := &DataPaths{
		WalletIsEncrypted: func() bool { return true },
		WalletUnlock:      func(string, int64) error { t.Fatal("2FA path not used"); return nil },
		WalletUnlock2FA: func(_, code string, _ int64) error {
			gotCode = code
			if code == "" {
				return twofa.ErrRequired
			}
			return nil
		},
	}
	pass, _ := json.Marshal("hunter2")
	timeout := json.RawMessage("60")
	if _, code, _ := execWalletPassphrasePaths(paths, []json.RawMessage{pass, timeout}); code != -13 {
		t.Fatalf("2-arg with 2FA code=%d want -13", code)
	}
	otp, _ := json.Marshal("123456")
	if _, code, msg := execWalletPassphrasePaths(paths, []json.RawMessage{pass, timeout, otp}); code != 0 {
		t.Fatalf("3-arg: %d %s", code, msg)
	}
	if gotCode != "123456" {
		t.Fatalf("otp passed %q", gotCode)
	}
}

func mustCodeNow(t *testing.T, secret string) string {
	t.Helper()
	c, err := twofa.CodeAt(secret, twofa.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}
