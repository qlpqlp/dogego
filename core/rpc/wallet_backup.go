// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"dogego/wallet"
)

// execBackupWallet copies wallet.json to destination (built-in wallet only).
// An unencrypted mainnet wallet is refused, same as dumpprivkey. When 2FA is on,
// a fresh approval is required because the copy includes spend keys or the authenticator.
func execBackupWallet(paths *DataPaths, params []json.RawMessage) (interface{}, int, string) {
	if code, msg := backupWalletExportPolicy(paths); code != 0 {
		return nil, code, msg
	}
	if len(params) != 1 {
		return nil, -32602, "Wrong number of arguments"
	}
	var dest string
	if err := json.Unmarshal(params[0], &dest); err != nil {
		return nil, -8, "backupwallet: destination must be a string"
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return nil, -8, "backupwallet: invalid destination"
	}
	if paths == nil || paths.WalletPath == nil {
		return nil, -1, "backupwallet: wallet is not implemented in DogeGo"
	}
	src := strings.TrimSpace(paths.WalletPath())
	if src == "" {
		return nil, -1, "backupwallet: wallet is not implemented in DogeGo"
	}
	if _, err := os.Stat(src); err != nil {
		return nil, -1, "backupwallet: wallet file not found"
	}
	dest = filepath.Clean(dest)
	if msg := backupDestProblem(dest, src); msg != "" {
		return nil, -8, "backupwallet: " + msg
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil && filepath.Dir(dest) != "." {
		return nil, -1, "backupwallet: " + err.Error()
	}
	payload, err := wallet.ReadBackupBundle(src)
	if err != nil {
		return nil, -1, "backupwallet: " + err.Error()
	}
	if err := os.WriteFile(dest, payload, 0o600); err != nil {
		return nil, -1, "backupwallet: " + err.Error()
	}
	return nil, 0, ""
}

// backupWalletExportPolicy treats a plaintext wallet copy as a key export.
// An encrypted wallet.json is ciphertext, so it does not need unlock. 2FA still
// applies because the bundle can include the authenticator secret.
func backupWalletExportPolicy(paths *DataPaths) (int, string) {
	if paths == nil {
		return 0, ""
	}
	if code, msg := rpcWallet2FAKeyExportCheck(paths, "backupwallet"); code != 0 {
		return code, msg
	}
	if rpcWalletIsEncrypted(paths) {
		return 0, ""
	}
	return rpcWalletRequireMainnetEncrypted(paths.ChainName, paths)
}

// backupDestProblem rejects network/device destinations (UNC shares would send the
// wallet and Windows credentials off-host) and anything that is not a regular file.
func backupDestProblem(dest, src string) string {
	norm := strings.ReplaceAll(dest, "/", `\`)
	if strings.HasPrefix(norm, `\\`) {
		return "network (UNC) and device paths are not allowed"
	}
	if vol := filepath.VolumeName(dest); strings.HasPrefix(vol, `\\`) {
		return "network (UNC) and device paths are not allowed"
	}
	if absDest, err := filepath.Abs(dest); err == nil {
		if absSrc, err := filepath.Abs(src); err == nil && strings.EqualFold(absDest, absSrc) {
			return "destination is the wallet file itself"
		}
	}
	if fi, err := os.Lstat(dest); err == nil && !fi.Mode().IsRegular() {
		return "destination exists and is not a regular file"
	}
	return ""
}
