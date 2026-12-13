// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dogego/chain"
)

func TestCheckBackupUnlockPassphraseAndSecrets(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	if _, err := w.Encrypt("hunter2"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckBackupUnlock(raw, "hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := CheckBackupUnlock(raw, "wrong"); err == nil || !strings.Contains(err.Error(), "did not open") {
		t.Fatalf("wrong passphrase: %v", err)
	}
	var df diskFile
	if err := json.Unmarshal(raw, &df); err != nil {
		t.Fatal(err)
	}
	nonce, err := hex.DecodeString(df.EncryptNonceHex)
	if err != nil || len(nonce) == 0 {
		t.Fatal(err)
	}
	nonce[0] ^= 0xff
	df.EncryptNonceHex = hex.EncodeToString(nonce)
	badNonce, err := json.Marshal(df)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckBackupUnlock(badNonce, "hunter2"); err == nil {
		t.Fatal("bad nonce should not unlock")
	}

	salt, nonce2, cipher, err := encryptSecrets("hunter2", walletSecrets{PrivKeyHex: "00"})
	if err != nil {
		t.Fatal(err)
	}
	badKey, err := json.Marshal(diskFile{
		Encrypted:        true,
		EncryptSaltHex:   hex.EncodeToString(salt),
		EncryptNonceHex:  hex.EncodeToString(nonce2),
		SecretsCipherHex: hex.EncodeToString(cipher),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckBackupUnlock(badKey, "hunter2"); err == nil || !strings.Contains(err.Error(), "bad private key") {
		t.Fatalf("bad key: %v", err)
	}
}
