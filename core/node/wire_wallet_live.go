// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/rpc"
	"dogego/store"
	"dogego/ui"
	"dogego/wallet"
	"dogego/wire"
)

func wireWalletLiveIndex(bs *BlockStoreCtx, paths *rpc.DataPaths, disk *wallet.Disk, j *store.HeaderJournal, raw *store.RawBlockStore, txIx *store.TxIndex, pool *mempool.Pool, pkhVer, shVer byte) {
	if bs == nil || disk == nil {
		return
	}
	_ = j
	_ = raw
	bs.SetWalletChainHooks(
		func(blockRaw []byte, h int64) error {
			// Announce before indexing. Indexing removes spent inputs, and a
			// change output would then look like a new payment.
			notifyWalletBlock(bs, disk, blockRaw, h)
			err := disk.IndexConnectedBlockRaw(blockRaw, pkhVer, shVer, h)
			if err != nil {
				applog.Line("wallet", "live index height "+strconv.FormatInt(h, 10)+": "+err.Error())
			}
			return err
		},
		disk.DisconnectBlocksAbove,
	)
	if paths != nil {
		paths.WalletOwnedUtxos = disk.OwnedUTXORows
		if paths.Utxo != nil {
			disk.SetChainstate(paths.Utxo)
		}
	}
	if bs.Utxo != nil {
		disk.SetChainstate(bs.Utxo)
	}
	watchWalletMempool(bs, pool, disk)
	go replaySkippedWalletSpends(bs, paths, disk, j, txIx, pkhVer, shVer)
	go rewindWalletHistoryForRescan(disk, j, txIx, pkhVer, shVer)
}

// walletOwnedReconcileTip is the chainstate height last compared with the wallet's
// unspent list. The comparison is repeated when that tip moves.
var walletOwnedReconcileTip atomic.Int64

func init() {
	walletOwnedReconcileTip.Store(-1)
}

// maybeReconcileWalletOwned drops wallet coins that chainstate has already spent.
// The balance list is not updated by a history row alone, so a spent output can
// stay in getbalance after the spending block was scanned.
func maybeReconcileWalletOwned(paths *rpc.DataPaths, disk *wallet.Disk, utxo *store.UtxoCache) {
	if disk == nil {
		return
	}
	if utxo == nil && paths != nil {
		utxo = paths.Utxo
	}
	if utxo == nil {
		return
	}
	tip := utxo.TipHeight()
	if tip < 0 || tip == walletOwnedReconcileTip.Load() {
		return
	}
	disk.SetChainstate(utxo)
	n, err := disk.DropOwnedMissingFromChainstate(utxo)
	if err != nil {
		applog.Line("wallet", "chainstate spend reconcile: "+err.Error())
		return
	}
	walletOwnedReconcileTip.Store(tip)
	if n == 0 {
		return
	}
	if paths != nil {
		refreshWalletOwnedCache(paths, disk)
	}
	ui.InvalidateWalletUtxoRows()
	applog.Line("wallet", fmt.Sprintf("removed %d wallet coin(s) already spent in chainstate through height %d", n, tip))
}

// replaySkippedWalletSpends applies confirmed sends the live index missed while
// the history cursor was behind the block that mined them.
func replaySkippedWalletSpends(bs *BlockStoreCtx, paths *rpc.DataPaths, disk *wallet.Disk, j *store.HeaderJournal, txIx *store.TxIndex, pkhVer, shVer byte) {
	if disk == nil {
		return
	}
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		var utxo *store.UtxoCache
		if bs != nil {
			utxo = bs.Utxo
		}
		if utxo != nil && utxo.TipHeight() >= 0 {
			maybeReconcileWalletOwned(paths, disk, utxo)
		}
		if utxo == nil || utxo.TipHeight() < 0 || txIx == nil || j == nil {
			time.Sleep(2 * time.Second)
			continue
		}
		n, err := disk.ReplayConfirmedSpends(utxo, func(txid string) (int64, bool) {
			hashLE, _, err := txIx.Lookup(txid)
			if err != nil {
				return 0, false
			}
			h, err := j.HeightByBlockHashLE(hashLE)
			if err != nil || h < 0 {
				return 0, false
			}
			return h, true
		}, pkhVer, shVer)
		if err != nil {
			applog.Line("wallet", "replay confirmed spends: "+err.Error())
			return
		}
		if n > 0 {
			ui.InvalidateWalletUtxoRows()
			applog.Line("wallet", "applied "+strconv.Itoa(n)+" confirmed wallet spend(s) missed while history scan lagged")
		}
		return
	}
}

// rewindWalletHistoryForRescan walks the scan cursor back to the earliest
// confirmed wallet transaction, then the history catch-up reads those stored
// blocks again. Change scripts come from the wallet's own transactions, so
// this does not need the spend seed.
func rewindWalletHistoryForRescan(disk *wallet.Disk, j *store.HeaderJournal, txIx *store.TxIndex, pkhVer, shVer byte) {
	if disk == nil {
		return
	}
	loggedRescan := false
	loggedChange := false
	var partialSince time.Time
	for {
		if disk.HDScriptsScanned() {
			return
		}
		if n := disk.AdoptOwnChangeScripts(pkhVer, shVer); n > 0 && !loggedChange {
			applog.Line("wallet", "tracked "+strconv.Itoa(n)+" change script(s) from the wallet's own transactions")
			loggedChange = true
		}
		if !disk.HDPublicScriptsReady() {
			time.Sleep(2 * time.Second)
			continue
		}
		hexes := disk.ListRememberedTxHex()
		if len(hexes) == 0 {
			if disk.HasOwnedCoins() {
				_ = disk.MarkHDScriptsScanned()
			}
			return
		}
		heightOf := func(txid string) (int64, bool) {
			if txIx == nil || j == nil {
				return 0, false
			}
			hashLE, _, err := txIx.Lookup(txid)
			if err != nil {
				return 0, false
			}
			h, err := j.HeightByBlockHashLE(hashLE)
			if err != nil || h < 0 {
				return 0, false
			}
			return h, true
		}
		minH, complete := walletActivityFloor(hexes, heightOf)
		if minH < 0 || !complete {
			if minH >= 0 && partialSince.IsZero() {
				partialSince = time.Now()
			}
			if minH < 0 || time.Since(partialSince) < 3*time.Minute {
				time.Sleep(2 * time.Second)
				continue
			}
		}
		cur := disk.MaxScannedBlockHeight()
		if cur < minH {
			time.Sleep(2 * time.Second)
			continue
		}
		if disk.HasOwnedCoins() && walletHistoryHasTxs(disk, hexes) {
			_ = disk.MarkHDScriptsScanned()
			return
		}
		if !loggedRescan {
			applog.Line("wallet", fmt.Sprintf("wallet history will rescan stored blocks from %d (cursor %d)", minH, cur))
			loggedRescan = true
		}
		disk.RequestHistoryRescan(minH)
		time.Sleep(2 * time.Second)
	}
}

func walletHistoryHasTxs(disk *wallet.Disk, hexes map[string]string) bool {
	if disk == nil {
		return false
	}
	have := make(map[string]struct{}, len(hexes))
	for _, row := range disk.ListScannedTx() {
		if row.TxID != "" {
			have[row.TxID] = struct{}{}
		}
	}
	for txid := range hexes {
		if _, ok := have[txid]; !ok {
			return false
		}
	}
	return true
}

// walletActivityFloor is the lowest confirmed height of a remembered wallet
// transaction or one of its inputs. complete is false when an input height is
// still unknown.
func walletActivityFloor(hexes map[string]string, heightOf func(txid string) (int64, bool)) (min int64, complete bool) {
	min = -1
	complete = true
	consider := func(h int64, ok bool) {
		if !ok || h < 0 {
			complete = false
			return
		}
		if min < 0 || h < min {
			min = h
		}
	}
	for txid, hexStr := range hexes {
		consider(heightOf(txid))
		raw, err := hex.DecodeString(hexStr)
		if err != nil || len(raw) == 0 {
			continue
		}
		tx, err := wire.DeserializeTx(raw)
		if err != nil || tx == nil {
			continue
		}
		for _, in := range tx.Vin {
			if consensus.IsNullOutpoint(&in) {
				continue
			}
			consider(heightOf(mempool.TxIDDisplayHex(in.PrevHash)))
		}
	}
	return min, complete
}
