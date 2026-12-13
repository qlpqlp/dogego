// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"

	"dogego/wallet"
)

// walletTxHistoryDeferReason mirrors ui/static/app.js shouldDeferHeavyWalletAPI for GET /api/wallet/txs.
// Returns empty string when history may load.
func walletTxHistoryDeferReason(cfg StartConfig) string {
	var ibd bool
	var connectLag int64
	var tip, cont int64 = -1, -1

	if cfg.ChainIBDSync != nil {
		snap := cfg.ChainIBDSync()
		ibd = snap.IBD
		tip = snap.Headers
		cont = snap.ContiguousRaw
		if snap.Blocks >= 0 && cont >= snap.Blocks {
			connectLag = cont - snap.Blocks
		}
	}
	if cfg.SyncSnapshot != nil {
		s := cfg.SyncSnapshot()
		if s.Headers >= 0 {
			tip = s.Headers
		}
		if s.ContiguousRaw >= 0 {
			cont = s.ContiguousRaw
		}
		if s.ChainActive >= 0 && cont >= s.ChainActive {
			connectLag = cont - s.ChainActive
		}
	}
	if p2pSnap := cfg.P2PSnapshot; p2pSnap != nil {
		if p := p2pSnap(); p != nil {
			if v, ok := p["initialblockdownload"].(bool); ok {
				ibd = v
			}
		}
	}
	if tip < 0 && cfg.RPCInvoke != nil {
		res := cfg.RPCInvoke("getblockchaininfo", nil)
		if info, ok := res["result"].(map[string]interface{}); ok {
			ibd, _ = info["initialblockdownload"].(bool)
			if lag, ok := intFromAny(info["dogego_connect_lag"]); ok {
				connectLag = lag
			}
			if h, ok := intFromAny(info["headers"]); ok {
				tip = h
			}
			if c, ok := intFromAny(info["dogego_contiguous_raw_height"]); ok {
				cont = c
			}
			if cont < 0 {
				if c, ok := intFromAny(info["contiguous_raw_height"]); ok {
					cont = c
				}
			}
		}
	}
	if tip < 0 && cfg.ActiveJournal() != nil {
		if t, _, err := journalTipForDashboard(cfg.ActiveJournal()); err == nil && t >= 0 {
			tip = t
		}
	}
	if cont < 0 {
		if c := contiguousHeightForAPI(cfg); c >= 0 {
			cont = c
		}
	}
	bodiesAtTip := tip >= 0 && cont >= 0 && cont >= tip
	env := walletDeferEnv(cfg)
	scanning, utxoWalk, scanPending := walletScanDeferFlags(cfg, env)
	utxoCount := walletScanBuildUtxoCount(cfg, env)
	return wallet.HistoryDeferReason(ibd, connectLag, scanning, utxoWalk, scanPending, utxoCount, bodiesAtTip)
}

func walletDeferEnv(cfg StartConfig) map[string]any {
	env := map[string]any{}
	// History list must not call getwalletinfo. That RPC walks chainstate and
	// the filter buttons sit there until the browser gives up.
	if cfg.WalletScanning != nil {
		attachWalletRescanStatusLight(env, cfg)
		if cfg.WalletScanning() {
			env["scanning"] = true
		}
		if _, _, utxos, ok := walletBalanceFromUtxoCache(cfg); ok {
			env["utxo_count"] = utxos
		} else {
			env["utxo_count"] = 0
		}
		env["utxo_count_known"] = true
		if cfg.ActiveWallet() != nil && walletHasScannedIndex(cfg.ActiveWallet()) {
			env["wallet_history_fast_path"] = true
		} else {
			env["wallet_listtransactions_utxo_walk"] = false
		}
		return env
	}
	attachWalletRescanStatus(env, cfg)
	if cfg.ActiveWallet() != nil {
		if _, _, utxos, ok := walletBalanceFromUtxoCache(cfg); ok {
			env["utxo_count"] = utxos
			return env
		}
	}
	if cfg.RPCInvoke != nil && !skipWalletInfoRPC(cfg) {
		res := cfg.RPCInvoke("getwalletinfo", nil)
		if info, ok := res["result"].(map[string]interface{}); ok {
			if c, ok := intFromAny(info["spendable_utxo_count"]); ok {
				env["utxo_count"] = int(c)
			}
		}
	}
	return env
}

func walletTxHistoryDeferReasonFromProbeState(invoke func(string, []json.RawMessage) map[string]interface{}, out CoreWalletProbeResult) string {
	var ibd bool
	var connectLag int64
	var tip, cont int64 = -1, -1
	if invoke != nil {
		res := invoke("getblockchaininfo", nil)
		if info, ok := res["result"].(map[string]interface{}); ok {
			ibd, _ = info["initialblockdownload"].(bool)
			if lag, ok := intFromAny(info["dogego_connect_lag"]); ok {
				connectLag = lag
			}
			if h, ok := intFromAny(info["headers"]); ok {
				tip = h
			}
			if c, ok := intFromAny(info["dogego_contiguous_raw_height"]); ok {
				cont = c
			}
			if cont < 0 {
				if c, ok := intFromAny(info["contiguous_raw_height"]); ok {
					cont = c
				}
			}
		}
	}
	bodiesAtTip := tip >= 0 && cont >= 0 && cont >= tip
	utxoWalk := out.WalletListTransactionsUtxoWalk != nil && *out.WalletListTransactionsUtxoWalk
	scanPending := out.WalletListTransactionsScanPending != nil && *out.WalletListTransactionsScanPending
	utxoCount := 0
	if out.SpendableUtxoCount != nil {
		utxoCount = *out.SpendableUtxoCount
	}
	return wallet.HistoryDeferReason(ibd, connectLag, out.WalletScanning, utxoWalk, scanPending, utxoCount, bodiesAtTip)
}

// attachWalletHistoryDeferStatus adds wallet_history_deferred + wallet_history_defer_reason to GET /api/wallet and summary.
func attachWalletHistoryDeferStatus(out map[string]any, cfg StartConfig) {
	if out == nil || cfg.ActiveWallet() == nil {
		return
	}
	reason := walletTxHistoryDeferReason(cfg)
	if reason == "" {
		return
	}
	out["wallet_history_deferred"] = true
	out["wallet_history_defer_reason"] = reason
}

func walletScanDeferFlags(cfg StartConfig, env map[string]any) (scanning, utxoWalk, scanPending bool) {
	scanning = env != nil && env["scanning"] == true
	if env != nil {
		utxoWalk = env["wallet_listtransactions_utxo_walk"] == true
		scanPending = env["wallet_listtransactions_scan_pending"] == true
	}
	if env != nil && (env["wallet_history_fast_path"] == true || env["wallet_listtransactions_utxo_walk"] != nil) {
		return scanning, utxoWalk, scanPending
	}
	if cfg.RPCInvoke == nil || skipWalletInfoRPC(cfg) {
		return scanning, utxoWalk, scanPending
	}
	res := cfg.RPCInvoke("getwalletinfo", nil)
	info, ok := res["result"].(map[string]interface{})
	if !ok {
		return scanning, utxoWalk, scanPending
	}
	if _, ok := info["scanning"]; ok {
		scanning = true
	}
	if p, ok := info["dogego_wallet_listtransactions_scan_pending"].(bool); ok && p {
		scanPending = true
	}
	if w, ok := info["dogego_wallet_listtransactions_utxo_walk"].(bool); ok && w {
		utxoWalk = true
	}
	return scanning, utxoWalk, scanPending
}

func walletScanBuildUtxoCount(cfg StartConfig, env map[string]any) int {
	if env != nil {
		if _, ok := env["utxo_count_known"]; ok {
			return walletEnvUtxoCount(env)
		}
	}
	n := walletEnvUtxoCount(env)
	if n > 0 || cfg.RPCInvoke == nil || skipWalletInfoRPC(cfg) {
		return n
	}
	res := cfg.RPCInvoke("getwalletinfo", nil)
	info, ok := res["result"].(map[string]interface{})
	if !ok {
		return n
	}
	if c, ok := intFromAny(info["spendable_utxo_count"]); ok && int(c) > n {
		n = int(c)
	}
	return n
}

func walletEnvUtxoCount(env map[string]any) int {
	if env == nil {
		return 0
	}
	if n, ok := intFromAny(env["utxo_count"]); ok {
		return int(n)
	}
	if n, ok := intFromAny(env["spendable_utxo_count"]); ok {
		return int(n)
	}
	return 0
}
