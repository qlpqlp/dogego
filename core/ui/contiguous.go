// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"strings"

	"dogego/rpc"
	"dogego/store"
)

// maxTipForContiguousScan is the header tip above which /api/summary avoids a full
// genesis→tip raw-body scan when no cached height is wired (prevents UI hangs).
const maxTipForContiguousScan = 50_000

// contiguousHeightForAPI returns cached contiguous raw height when ContiguousRawHeight is set.
func contiguousHeightForAPI(cfg StartConfig) int64 {
	if cfg.SyncSnapshot != nil {
		return cfg.SyncSnapshot().ContiguousRaw
	}
	if cfg.ContiguousRawHeight != nil {
		return cfg.ContiguousRawHeight()
	}
	if cfg.ActiveJournal() == nil || cfg.ActiveRawBlocks() == nil {
		return -1
	}
	tip, _, err := journalTipForDashboard(cfg.ActiveJournal())
	if err != nil || tip < 0 || tip > maxTipForContiguousScan {
		return -1
	}
	if ch, err := store.ContiguousRawBodyHeight(cfg.ActiveJournal(), cfg.ActiveRawBlocks()); err == nil {
		return ch
	}
	return -1
}

// chainActiveHeightForAPI returns Core chainActive (UTXO/connect tip), not stored bodies ahead of ConnectBlock.
func chainActiveHeightForAPI(cfg StartConfig, headerTip int64) int64 {
	if cfg.SyncSnapshot != nil {
		return cfg.SyncSnapshot().ChainActive
	}
	if cfg.UtxoCache != nil || cfg.ContiguousRawHeight != nil {
		paths := rpc.DataPaths{
			ContiguousRawHeight: cfg.ContiguousRawHeight,
		}
		if cfg.UtxoCache != nil {
			paths.Utxo = cfg.UtxoCache()
		}
		if cfg.ActiveJournal() != nil && cfg.ActiveRawBlocks() != nil {
			return rpc.ActiveChainBlockHeight(cfg.ActiveJournal(), cfg.ActiveRawBlocks(), &paths)
		}
		if paths.Utxo != nil && paths.Utxo.TipHeight() >= 0 {
			tip := paths.Utxo.TipHeight()
			if cfg.ContiguousRawHeight != nil {
				if cont := cfg.ContiguousRawHeight(); cont >= 0 && tip > cont {
					return cont
				}
			}
			return tip
		}
	}
	if cfg.ChainIBDSync != nil {
		snap := cfg.ChainIBDSync()
		if snap.Blocks >= 0 {
			return snap.Blocks
		}
	}
	if cfg.ActiveRawBlocks() == nil {
		if headerTip >= 0 {
			return headerTip
		}
		return 0
	}
	return rpc.ActiveChainBlockHeight(cfg.ActiveJournal(), cfg.ActiveRawBlocks())
}

// chainStatsHints returns (chainActive, storedBodies) for BuildChainStats / live cache.
func chainStatsHints(cfg StartConfig) (chainActive, storedBodies int64) {
	if cfg.SyncSnapshot != nil {
		snap := cfg.SyncSnapshot()
		return snap.ChainActive, snap.ContiguousRaw
	}
	tip := int64(-1)
	if cfg.ActiveJournal() != nil {
		tip, _, _ = journalTipForDashboard(cfg.ActiveJournal())
	}
	return chainActiveHeightForAPI(cfg, tip), contiguousHeightForAPI(cfg)
}

// rpcChainFromUISlug maps UI network slug to JSON-RPC chain name (main / test).
func rpcChainFromUISlug(slug string) string {
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case "main", "mainnet":
		return "main"
	default:
		return "test"
	}
}
