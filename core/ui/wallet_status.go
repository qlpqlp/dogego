// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"fmt"

	"dogego/wallet"
)

// walletLoaded reports whether a wallet.json instance is attached to this node.
func walletLoaded(cfg StartConfig) bool {
	return cfg.ActiveWallet() != nil
}

// walletRPCReady reports whether send/list wallet RPC bridges are wired (full node).
func walletRPCReady(cfg StartConfig) bool {
	return cfg.WalletSend != nil
}

// walletAddressReady reports whether getnewaddress can run (wallet disk + in-process RPC).
func walletAddressReady(cfg StartConfig) bool {
	return cfg.ActiveWallet() != nil && cfg.RPCInvoke != nil
}

// walletStatusJSON is returned by GET /api/wallet for Receive/Send tabs.
func walletStatusJSON(w *wallet.Disk, network string) map[string]any {
	if w == nil {
		return map[string]any{"enabled": false, "network": network}
	}
	addr := w.CurrentReceiveAddress()
	if addr == "" {
		addr = w.Address()
	}
	hdpath := ""
	if addr != "" {
		if p, _, ok := w.AddressHDPath(addr); ok {
			hdpath = p
		}
	}
	out := map[string]any{
		"enabled":                true,
		"address":                addr,
		"path":                   hdpath,
		"encrypted":              w.IsEncrypted(),
		"unlocked":               w.IsUnlocked(),
		"private_keys_enabled":   !w.IsEncrypted() || w.IsUnlocked(),
		"network":                network,
		"pq_commitments_enabled": w.PqCommitmentsEnabled(),
		"avoid_reuse":            w.AvoidReuse(),
	}
	if until := w.UnlockUntil(); until > 0 && w.IsEncrypted() && w.IsUnlocked() {
		out["unlocked_until"] = until
	}
	for k, v := range w.PQStatus() {
		out[k] = v
	}
	attachWalletKeypoolStatus(out, w)
	attachWallet2FAStatus(out, w)
	attachWalletImportStatus(out)
	if w.HDSeedIDHex() != "" {
		out["hd_wallet"] = true
	}
	if wallet.MainnetRequiresEncryption(network) && !w.IsEncrypted() {
		out["mainnet_encryption_required"] = true
	}
	return out
}

// attachWalletEncryptionStatus adds disk encryption flags for dashboard polling before GET /api/wallet.
func attachWalletEncryptionStatus(summary map[string]any, w *wallet.Disk) {
	if summary == nil || w == nil {
		return
	}
	summary["wallet_encrypted"] = w.IsEncrypted()
	summary["wallet_unlocked"] = w.IsUnlocked()
	summary["wallet_private_keys_enabled"] = !w.IsEncrypted() || w.IsUnlocked()
	if until := w.UnlockUntil(); until > 0 && w.IsEncrypted() && w.IsUnlocked() {
		summary["wallet_unlocked_until"] = until
	}
}

// attachLiveWalletFields keeps encryption, receive-address, and history-scan flags on every
// live overlay so the dashboard does not flip the lock icon / unlock banner while P2P is
// still warming, and so Receive keeps a QR address even when full BuildSummaryMap is
// deferred during IBD (UI starts before Late.Wallet is bound).
func attachLiveWalletFields(summary map[string]any, cfg StartConfig) {
	if summary == nil {
		return
	}
	if !walletLoaded(cfg) {
		summary["wallet_enabled"] = false
		summary["wallet_address"] = ""
		summary["wallet_address_ready"] = false
		summary["wallet_rpc_ready"] = false
		return
	}
	w := cfg.ActiveWallet()
	retireDetectedReceives(cfg, false)
	summary["wallet_enabled"] = true
	summary["wallet_rpc_ready"] = walletRPCReady(cfg)
	summary["wallet_address_ready"] = walletAddressReady(cfg)
	summary["wallet_address"] = walletAddr(w)
	attachWalletEncryptionStatus(summary, w)
	attachWalletRescanStatusLight(summary, cfg)
	attachWalletImportStatus(summary)
}

func attachWalletKeypoolStatus(out map[string]any, w *wallet.Disk) {
	if out == nil || w == nil {
		return
	}
	recv := w.KeypoolSize()
	chg := w.ChangeKeypoolSize()
	if recv > 0 {
		out["keypool_size"] = recv
	}
	if chg > 0 {
		out["change_keypool_size"] = chg
	}
	entries := w.HDKeypoolCoreIndexEntries()
	if len(entries) == 0 {
		return
	}
	out["pool_core_indices_stored"] = len(entries)
	idx := make(map[string]int64, len(entries))
	for _, e := range entries {
		idx[fmt.Sprintf("%d", e.ReceiveIndex)] = e.CoreIndex
	}
	out["hd_keypool_core_index"] = idx
}
