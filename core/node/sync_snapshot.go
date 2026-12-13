// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"dogego/rpc"
	"dogego/store"
	"dogego/wallet"
)

// BuildLiveSyncSnapshot returns one rewind-aware view of header/body/UTXO/wallet
// cursors. Values may decrease after a validated rewind; callers must not paint
// over this with stale monotonic disk snapshots.
func BuildLiveSyncSnapshot(
	j *store.HeaderJournal,
	bs *BlockStoreCtx,
	utxo *store.UtxoCache,
	disk *wallet.Disk,
	contiguousFn func() int64,
) rpc.SyncSnapshot {
	snap := rpc.SyncSnapshot{
		Headers:         -1,
		ContiguousRaw:   -1,
		ChainActive:     -1,
		Wallet:          -1,
		WalletSpendable: -1,
	}
	if j != nil {
		if tip, err := j.TipHeight(); err == nil {
			snap.Headers = tip
		}
	}
	if contiguousFn != nil {
		snap.ContiguousRaw = contiguousFn()
	} else if bs != nil {
		snap.ContiguousRaw = bs.ContiguousRawHeight()
	}
	if utxo != nil {
		snap.ChainActive = utxo.TipHeight()
	}
	if snap.ChainActive < 0 && j != nil {
		if dir := j.ChainDir(); dir != "" {
			if m, err := store.LoadChainActiveManifest(dir); err == nil && m != nil && m.UtxoTipHeight >= 0 {
				snap.ChainActive = m.UtxoTipHeight
			} else if tip, err := store.ReadUtxoSnapshotDiskTip(store.UtxoSnapshotPath(dir)); err == nil && tip >= 0 {
				snap.ChainActive = tip
			}
		}
	}
	if disk != nil {
		snap.Wallet = disk.MaxScannedBlockHeight()
	}
	// Spendable only when wallet history has indexed the connected tip.
	if snap.ChainActive >= 0 && snap.Wallet >= snap.ChainActive {
		snap.WalletSpendable = snap.ChainActive
	} else if snap.Wallet >= 0 && snap.ChainActive >= 0 {
		if snap.Wallet < snap.ChainActive {
			snap.WalletSpendable = snap.Wallet
		} else {
			snap.WalletSpendable = snap.ChainActive
		}
	}
	return snap
}
