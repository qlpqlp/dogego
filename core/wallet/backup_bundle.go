// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"dogego/wallet/twofa"
)

// ReadBackupBundle returns wallet.json, plus the authenticator sidecar when one exists.
// The sidecar is nested under dogego_twofa so one file restores the wallet and 2FA.
// A wallet with no authenticator is returned unchanged.
func ReadBackupBundle(walletPath string) ([]byte, error) {
	b, err := os.ReadFile(walletPath)
	if err != nil {
		return nil, err
	}
	side := twofa.PathForWallet(walletPath)
	if side == "" {
		return b, nil
	}
	tb, err := os.ReadFile(side)
	if err != nil || len(bytes.TrimSpace(tb)) == 0 {
		return b, nil
	}
	if err := validateTwoFAJSON(tb); err != nil {
		return b, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return b, nil
	}
	obj["dogego_twofa"] = json.RawMessage(bytes.TrimSpace(tb))
	out, err := json.Marshal(obj)
	if err != nil {
		return b, nil
	}
	return out, nil
}

// SplitWalletBackup separates a downloaded bundle from a plain wallet.json.
// walletJSON is safe to parse as diskFile. twofaJSON is empty when the backup has no authenticator.
func SplitWalletBackup(data []byte) (walletJSON, twofaJSON []byte, err error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, nil, fmt.Errorf("wallet backup is empty")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, nil, fmt.Errorf("not a DogeGo wallet backup")
	}
	raw := bytes.TrimSpace(obj["dogego_twofa"])
	if len(raw) == 0 || string(raw) == "null" {
		return data, nil, nil
	}
	if err := validateTwoFAJSON(raw); err != nil {
		return nil, nil, err
	}
	delete(obj, "dogego_twofa")
	walletJSON, err = json.Marshal(obj)
	if err != nil {
		return nil, nil, err
	}
	return walletJSON, raw, nil
}

func validateTwoFAJSON(raw []byte) error {
	f, err := os.CreateTemp("", "dogego-2fa-*.json")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	g, err := twofa.Load(name)
	if err != nil || g == nil || !g.Enabled() {
		return fmt.Errorf("wallet backup has a bad authenticator")
	}
	return nil
}

// installBackupTwoFA writes the authenticator next to wallet.json.
// overwrite replaces a sidecar left from the previous wallet.
func installBackupTwoFA(walletPath string, raw []byte, overwrite bool) error {
	if err := validateTwoFAJSON(raw); err != nil {
		return err
	}
	dest := twofa.PathForWallet(walletPath)
	if dest == "" {
		return fmt.Errorf("wallet path unknown")
	}
	if !overwrite {
		if _, err := os.Stat(dest); err == nil {
			return nil
		}
	}
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, bytes.TrimSpace(raw), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func stripBackupTwoFA(walletPath string, original []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(original, &obj); err != nil {
		return err
	}
	if _, ok := obj["dogego_twofa"]; !ok {
		return nil
	}
	delete(obj, "dogego_twofa")
	out, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	tmp := walletPath + ".strip-tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, walletPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
