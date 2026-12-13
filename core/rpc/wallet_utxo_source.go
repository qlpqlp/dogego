// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"errors"

	"dogego/store"
)

// walletConfirmedUTXORows returns confirmed UTXO rows for wallet coin selection from the in-memory cache.
func walletConfirmedUTXORows(paths *DataPaths, scripts [][]byte, maxResults int) ([]store.UtxoDumpRow, error) {
	if paths != nil && paths.WalletOwnedUtxos != nil {
		rows := paths.WalletOwnedUtxos()
		if maxResults > 0 && len(rows) > maxResults {
			rows = rows[:maxResults]
		}
		return rows, nil
	}
	if len(scripts) > 0 {
		if cached, ok := tryLoadWalletUtxoCacheRows(paths, scripts); ok {
			if maxResults > 0 && len(cached) > maxResults {
				return cached[:maxResults], nil
			}
			return cached, nil
		}
	}
	// A cache miss must not walk 225M chainstate coins on the UI/RPC thread
	// before P2P has started (live: getwalletinfo forEachCoin blocked dial).
	// Answer Core RPC_IN_WARMUP instead of an empty list: "no coins" made
	// getbalance read 0 and fundrawtransaction fail with Insufficient funds.
	if !store.BootIsReady() && paths != nil && paths.Utxo != nil && paths.Utxo.DiskBacked() {
		return nil, errWalletCoinsWarmup
	}
	rows, err := walletConfirmedUTXORowsFromUtxo(paths, scripts, maxResults)
	if err != nil {
		return nil, err
	}
	if len(scripts) > 0 && maxResults == 0 && len(rows) > 0 {
		persistWalletUtxoCacheRows(paths, scripts, rows)
	}
	return rows, nil
}

// errWalletCoinsWarmup maps to RPC_IN_WARMUP (-28).
var errWalletCoinsWarmup = errors.New("Loading wallet coins, node is still starting")

// RefreshWalletUtxoCache rebuilds wallet_utxo_scan.cache.json from the wallet-owned
// coin index. It must not walk global chainstate: early-RPC catch-up used to do
// that after the first history pass and froze the loop ~20 blocks behind tip.
func RefreshWalletUtxoCache(paths *DataPaths, scripts [][]byte) {
	if paths == nil || paths.WalletOwnedUtxos == nil {
		return
	}
	persistWalletUtxoCacheRows(paths, scripts, paths.WalletOwnedUtxos())
}

func walletConfirmedUTXORowsFromUtxo(paths *DataPaths, scripts [][]byte, maxResults int) ([]store.UtxoDumpRow, error) {
	if paths == nil || paths.Utxo == nil {
		return nil, nil
	}
	if len(scripts) > 0 {
		set := make(map[string]struct{}, len(scripts))
		for _, s := range scripts {
			set[string(s)] = struct{}{}
		}
		return paths.Utxo.FilterRowsByScriptSet(set, maxResults), nil
	}
	rows := paths.Utxo.DumpRows()
	if maxResults > 0 && len(rows) > maxResults {
		return rows[:maxResults], nil
	}
	return rows, nil
}

// WalletConfirmedUTXORowsFromChainstate is the one-time upgrade/recovery path
// used to seed the wallet-owned index from current chainstate.
func WalletConfirmedUTXORowsFromChainstate(paths *DataPaths, scripts [][]byte) ([]store.UtxoDumpRow, error) {
	return walletConfirmedUTXORowsFromUtxo(paths, scripts, 0)
}

// walletLookupOutpoint resolves a confirmed UTXO by RPC txid and vout.
func walletLookupOutpoint(paths *DataPaths, rpcTxid string, vout uint32) (store.UtxoEntry, bool) {
	if paths == nil || paths.Utxo == nil {
		return store.UtxoEntry{}, false
	}
	return paths.Utxo.Lookup(rpcTxid, vout)
}
