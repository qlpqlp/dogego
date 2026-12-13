// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"dogego/consensus"
	"dogego/wallet/twofa"
	"dogego/wire"
)

// rpcWallet2FAGuard returns the wallet 2FA guard; a load error fails closed.
func rpcWallet2FAGuard(paths *DataPaths) (*twofa.Guard, int, string) {
	if paths == nil || paths.Wallet2FA == nil {
		return nil, 0, ""
	}
	g, err := paths.Wallet2FA()
	if err != nil {
		return nil, -1, err.Error()
	}
	return g, 0, ""
}

// walletOutgoingKoinu sums spendable outputs that do not pay this wallet's spend scripts.
func walletOutgoingKoinu(paths *DataPaths, tx *wire.Tx) int64 {
	own := walletScriptSet(rpcWalletSpendScripts(paths))
	var out int64
	for _, o := range tx.Vout {
		if consensus.IsUnspendableScript(o.PkScript) {
			continue
		}
		if _, ok := own[hex.EncodeToString(o.PkScript)]; ok {
			continue
		}
		out += o.Value
	}
	return out
}

// rpcWallet2FASpendCheck refuses wallet signing above the 2FA send threshold
// unless a code was verified in the last twofa.ApprovalWindow.
func rpcWallet2FASpendCheck(paths *DataPaths, tx *wire.Tx) (int, string) {
	g, code, msg := rpcWallet2FAGuard(paths)
	if code != 0 || g == nil || tx == nil {
		return code, msg
	}
	if g.ConsumeSend(walletOutgoingKoinu(paths, tx)) {
		return 0, ""
	}
	return -13, fmt.Sprintf("Error: wallet 2FA approval required for transactions above %s DOGE. Call dogego_walletotp \"<code>\" (one approval per transaction) and retry within %d minutes.",
		formatDOGEKoinu(g.SendThresholdKoinu()), int(twofa.ApprovalWindow.Minutes()))
}

// rpcWallet2FAKeyExportCheck makes private key export (dumpprivkey, dumpwallet) need a fresh
// approval when 2FA is on; exported keys could otherwise sign any amount elsewhere.
func rpcWallet2FAKeyExportCheck(paths *DataPaths, method string) (int, string) {
	g, code, msg := rpcWallet2FAGuard(paths)
	if code != 0 || g == nil {
		return code, msg
	}
	if g.ConsumeSend(math.MaxInt64) {
		return 0, ""
	}
	return -13, fmt.Sprintf("Error: wallet 2FA approval required for %s. Call dogego_walletotp \"<code>\" and retry within %d minutes.",
		method, int(twofa.ApprovalWindow.Minutes()))
}

func formatDOGEKoinu(k int64) string {
	return fmt.Sprintf("%.8g", float64(k)/1e8)
}

// execDogegoWalletOTP verifies a 2FA code and approves large wallet sends for a short window.
func execDogegoWalletOTP(paths *DataPaths, params []json.RawMessage) (interface{}, int, string) {
	if len(params) != 1 {
		return nil, -32602, "Wrong number of arguments"
	}
	var otp string
	if err := json.Unmarshal(params[0], &otp); err != nil {
		return nil, -8, "dogego_walletotp: code must be a string"
	}
	g, code, msg := rpcWallet2FAGuard(paths)
	if code != 0 {
		return nil, code, msg
	}
	if g == nil || !g.Enabled() {
		return nil, -4, "dogego_walletotp: wallet 2FA is not enabled"
	}
	until, err := g.ApproveSend(otp)
	if err != nil {
		return nil, rpcWallet2FAErrCode(err), "dogego_walletotp: " + err.Error()
	}
	return map[string]interface{}{
		"approved_until":      until.Unix(),
		"send_threshold":      float64(g.SendThresholdKoinu()) / 1e8,
		"recovery_codes_left": g.Status().RecoveryCodesLeft,
	}, 0, ""
}

func rpcWallet2FAErrCode(err error) int {
	switch {
	case errors.Is(err, twofa.ErrRequired), errors.Is(err, twofa.ErrInvalidCode):
		return -14
	case errors.Is(err, twofa.ErrLockedOut):
		return -13
	default:
		return -1
	}
}
