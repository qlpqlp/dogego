// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"sync"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/rpc"
	"dogego/store"
	"dogego/ui"
	"dogego/wallet"
	"dogego/wallet/corewallet"
)

func wireWalletHD(paths *rpc.DataPaths, disk *wallet.Disk, wifVer, pkhVer, shVer byte) {
	if paths == nil || disk == nil {
		return
	}
	paths.WalletDefaultAddress = func() string { return disk.DefaultAddress() }
	paths.WalletPeekReceiveAddress = func() string { return disk.PeekReceiveAddress() }
	paths.WalletPeekChangeAddress = func() string { return disk.PeekChangeAddress() }
	paths.WalletCommitChangeAddress = func(addr string) error { return disk.CommitChangeAddress(addr) }
	paths.WalletListDescriptors = func(chainName string) []rpc.WalletDescriptorRow {
		net := chain.RebootTestnet
		if chainName == "main" {
			net = chain.MainnetDogecoin
		}
		p, err := chain.ParamsFor(net)
		if err != nil {
			return nil
		}
		rows := disk.ListDescriptors(p.PubkeyHashAddrID, p.ScriptHashAddrID)
		out := make([]rpc.WalletDescriptorRow, len(rows))
		for i, r := range rows {
			out[i] = rpc.WalletDescriptorRow{Desc: r.Desc, Timestamp: r.Timestamp, Active: r.Active, Internal: r.Internal}
		}
		return out
	}
	paths.WalletAvoidReuse = func() bool { return disk.AvoidReuse() }
	paths.WalletSetAvoidReuse = func(v bool) error { return disk.SetAvoidReuse(v) }
	paths.WalletPqCommitmentsEnabled = func() bool { return disk.PqCommitmentsEnabled() }
	paths.WalletSetPqCommitmentsEnabled = func(v bool) error { return disk.SetPqCommitmentsEnabled(v) }
	paths.WalletPqCarrierEnabled = func() bool { return disk.PqCarrierEnabled() }
	paths.WalletSetPqCarrierEnabled = func(v bool) error { return disk.SetPqCarrierEnabled(v) }
	paths.WalletPQCarrierKeyMaterial = func(tag string) (string, []byte, []byte, error) {
		return disk.PQCarrierKeyMaterial(tag)
	}
	paths.WalletNextPQCommit = func() (string, string, error) { return disk.NextPQCommitment() }
	_ = disk.EnsurePQReady()
	paths.WalletIsScriptReused = func(pk []byte) bool { return disk.IsRecvScriptReused(pk) }
	disk.SetNetAddrVersions(pkhVer, shVer)
	disk.RebuildUsedRecvScripts(pkhVer, shVer)
	paths.WalletRebuildUsedRecvScripts = func() { disk.RebuildUsedRecvScripts(pkhVer, shVer) }
	paths.WalletAddImportedDescriptor = func(desc string, ts int64, internal, spendable bool) error {
		return disk.AddImportedDescriptor(desc, ts, internal, spendable)
	}
	paths.WalletAddress = paths.WalletDefaultAddress
	paths.WalletSpendScripts = func() [][]byte { return disk.SpendScripts() }
	paths.WalletContainsAddress = func(addr string) bool { return disk.ContainsAddress(addr) }
	paths.WalletNewAddress = func() (string, error) { return disk.NewReceiveAddress() }
	paths.WalletNewChangeAddress = func() (string, error) { return disk.NewChangeAddress() }
	paths.WalletKeypoolRefill = func(n int) error { return disk.KeypoolRefill(n) }
	paths.WalletReplayCorePool = func(entries []corewallet.PoolEntry) (wallet.PoolReplayResult, error) {
		return disk.ReplayCorePoolIntoHDKeypool(entries)
	}
	paths.WalletImportCoreHDSeed = func(hd corewallet.CoreHDSeed) (string, int, error) {
		return disk.AddCoreHDSeed(hd.Seed, hd.Split, hd.ExtIssued, hd.IntIssued)
	}
	paths.WalletWIFForAddress = func(addr string) (string, error) {
		priv, err := disk.PrivKeyForAddress(addr)
		if err != nil {
			return "", err
		}
		return chain.EncodeWIF(priv.Serialize(), wifVer, true)
	}
	paths.WalletHDFormat = func() string {
		if disk.HDEnabled() {
			return "hd"
		}
		return ""
	}
	paths.WalletKeypoolSize = func() int { return disk.KeypoolSize() }
	paths.WalletChangeKeypoolSize = func() int { return disk.ChangeKeypoolSize() }
	paths.WalletHDKeypoolCoreIndex = func() []wallet.HDKeypoolCoreIndexEntry { return disk.HDKeypoolCoreIndexEntries() }
	paths.WalletAddressInReceiveKeypool = func(addr string) bool { return disk.IsReceiveInKeypool(addr) }
	paths.WalletAddressInChangeKeypool = func(addr string) bool { return disk.IsChangeInKeypool(addr) }
	paths.WalletAddressIsNodeTip = func(addr string) bool { return disk.IsNodeTipAddress(addr) }
	paths.WalletAddressCorePoolIndex = func(addr string) (int64, bool) { return disk.CorePoolIndexForAddress(addr) }
	paths.WalletKnownAddresses = func() []string {
		return disk.KnownAddresses(pkhVer, shVer)
	}
	paths.WalletAddressHDPath = func(addr string) (hdpath string, ischange bool, ok bool) {
		return disk.AddressHDPath(addr)
	}
	paths.WalletMasterKeyFingerprint = func() (uint32, bool) { return disk.MasterKeyFingerprint() }
	paths.WalletCompressedPubKeyForAddress = func(addr string) ([]byte, bool) {
		return disk.CompressedPubKeyForAddress(addr)
	}
	paths.WalletHDSeedID = func() string { return disk.HDSeedIDHex() }
	paths.WalletImportMnemonic = func(mnemonic, passphrase string) (string, error) {
		return disk.RestoreFromMnemonic(mnemonic, passphrase)
	}
	paths.WalletImportBIP38 = func(encrypted, passphrase string) (string, error) {
		return disk.ImportBIP38(encrypted, passphrase, wifVer, pkhVer)
	}
	paths.WalletListAddresses = func() []rpc.WalletAddressEntry {
		rows := disk.ListAddressEntries(pkhVer, shVer)
		out := make([]rpc.WalletAddressEntry, len(rows))
		for i, r := range rows {
			out[i] = rpc.WalletAddressEntry{
				Address: r.Address, HDPath: r.HDPath, IsChange: r.IsChange,
				Label: r.Label, WatchOnly: r.WatchOnly, IsCosigner: r.IsCosigner,
				IsKeypool: r.IsKeypool, IsNodeTip: r.IsNodeTip, IsFamily: r.IsFamily,
				IsHDRoot: r.IsHDRoot, HDChildren: r.HDChildren, IsImported: r.IsImported,
				HDKeypoolCoreIndex: r.HDKeypoolCoreIndex, Balance: r.Balance,
			}
		}
		return out
	}
}

func wireWalletRescan(paths *rpc.DataPaths, disk *wallet.Disk, j *store.HeaderJournal, raw *store.RawBlockStore, pkhVer, shVer byte, filters *store.BlockFilterIndex) {
	if paths == nil || disk == nil {
		return
	}
	disk.SetBlockFilterIndex(filters)
	paths.WalletIsScanning = WalletIsScanning
	paths.WalletMaxScannedBlockHeight = func() int64 { return disk.MaxScannedBlockHeight() }
	paths.WalletListScannedTx = func() []wallet.ScannedTx { return disk.ListScannedTx() }
	paths.WalletSendFeeLookup = func(txid string) (int64, bool) { return disk.LookupSendFee(txid) }
	paths.WalletRememberTxHex = func(txid, hexStr string) error { return disk.RememberTxHex(txid, hexStr) }
	paths.WalletTxHexLookup = func(txid string) (string, bool) { return disk.LookupTxHex(txid) }
	paths.WalletRescanBlocks = func(start int64) error {
		if j == nil || raw == nil {
			return wallet.ErrNoRawBlocks
		}
		cont := walletCatchUpContiguous(paths, j, raw)
		if cont < 0 {
			return fmt.Errorf("rescan: stored block height is not ready")
		}
		if start < 0 {
			start = 0
		}
		if start > cont {
			return fmt.Errorf("rescan: start height %d is past stored blocks %d", start, cont)
		}
		if n := disk.PrepareRescanScripts(pkhVer, shVer); n > 0 {
			applog.Line("wallet", fmt.Sprintf("tracked %d change script(s) before rescan from %d", n, start))
		}
		if err := disk.RecheckOwnedAgainstChainstate(); err != nil {
			applog.Line("wallet", "rescan: chainstate coin recheck: "+err.Error())
		}
		applog.Line("wallet", fmt.Sprintf("rescan stored blocks %d through %d; chainstate coin walk runs alongside", start, cont))
		setWalletScanning(true)
		defer setWalletScanning(false)
		err := disk.RescanBlocksReplacingOwned(j, raw, pkhVer, shVer, start, cont, nil)
		if err == nil {
			_ = disk.MarkHDScriptsScanned()
			rpc.RefreshWalletUtxoCache(paths, disk.TrackedScripts())
			ui.InvalidateWalletUtxoRows()
		}
		return err
	}
	paths.WalletRescanBlocksThrough = func(start, end int64) error {
		if j == nil || raw == nil {
			return wallet.ErrNoRawBlocks
		}
		// Scanning flag is owned by the catch-up loop for multi-chunk runs.
		// The yield compares against the live contiguous height, not the fixed end of
		// this pass: judging a scan by a height it was never going to reach meant every
		// newly announced block unwound the whole scan.
		chunks := 0
		return disk.RescanBlocksThrough(j, raw, pkhVer, shVer, start, end, func() error {
			chunks++
			if chunks == 1 || chunks%8 == 0 {
				applog.Line("wallet", fmt.Sprintf("history scan cursor %d toward %d", disk.MaxScannedBlockHeight(), end))
			}
			if chunks <= walletScanMinChunksBeforeYield {
				return nil
			}
			if shouldDeferWalletCatchUpForLiveTip(paths, j, walletCatchUpContiguous(paths, j, raw)) {
				return errWalletScanYieldedForTipFollow
			}
			return nil
		})
	}
}

// wireWalletUtxoCacheOnAdvance persists wallet_utxo_scan.cache.json after connect advances (debounced).
func wireWalletUtxoCacheOnAdvance(bs *BlockStoreCtx, paths *rpc.DataPaths, disk *wallet.Disk) {
	if bs == nil || paths == nil || disk == nil {
		return
	}
	var st struct {
		mu         sync.Mutex
		lastHeight int64
		lastAt     time.Time
	}
	bs.AppendOnChainActiveAdvance(func(h int64) {
		st.mu.Lock()
		defer st.mu.Unlock()
		if h == st.lastHeight {
			return
		}
		if st.lastHeight >= 0 && h-st.lastHeight < 4 && time.Since(st.lastAt) < 15*time.Second {
			return
		}
		st.lastHeight = h
		st.lastAt = time.Now()
		rpc.RefreshWalletUtxoCache(paths, disk.TrackedScripts())
	})
}

// walletChainstateSeedNeeded is true until the owned index has been merged with
// one full chainstate walk. The history cursor cannot decide this: a wallet
// scanned before the owned index existed has its cursor at tip and no
// owned_coins, and the block scan never revisits the blocks that made its coins.
// The walk (tens of millions of coins on mainnet) runs once, in the background.
//
// It waits until chainstate has reached the history cursor. Below the cursor
// the history scan never revisits a block and deep connect skips the wallet
// hook, so a coin created between the walk height and the cursor was found by
// neither (live: chainstate rebuilt from 1.6M with the cursor at 6.44M).
func walletChainstateSeedNeeded(seeded bool, utxoTip, historyCursor int64) bool {
	return !seeded && utxoTip >= 0 && utxoTip >= historyCursor-walletSeedCursorSlack
}

// walletSeedCursorSlack stays under the 512-block connect lag at which
// ConnectBlock still runs the wallet hook, so the blocks between chainActive and
// the cursor are indexed as they connect.
const walletSeedCursorSlack = 256

const (
	walletWarmPoll     = 2 * time.Second
	walletReseedPoll   = 30 * time.Second
	walletSeedWaitNote = 30 * time.Minute
	walletSeedRetry    = 10 * time.Minute
)

// wireWalletUtxoCacheWarm repairs and refreshes the wallet-owned coin index in
// the background once chainstate is loaded: first from wallet history, then, if
// the index was never checked against chainstate, from one chainstate walk.
// The walk check repeats so a reseed requested by a rewind runs without a restart.
func wireWalletUtxoCacheWarm(ctx context.Context, paths *rpc.DataPaths, disk *wallet.Disk, pkhVer, shVer byte) {
	if paths == nil || disk == nil || paths.Utxo == nil {
		return
	}
	sleep := func(d time.Duration) bool {
		if ctx == nil {
			time.Sleep(d)
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	go func() {
		for paths.Utxo.TipHeight() < 0 || !store.BootIsReady() {
			if !sleep(walletWarmPoll) {
				return
			}
		}
		restoreWalletOwnedFromHistory(paths, disk, pkhVer, shVer)
		var lastNote time.Time
		for {
			utxoTip := paths.Utxo.TipHeight()
			cursor := disk.MaxScannedBlockHeight()
			if walletChainstateSeedNeeded(disk.OwnedIndexSeeded(), utxoTip, cursor) {
				if !seedWalletOwnedFromChainstate(ctx, paths, disk) && !sleep(walletSeedRetry) {
					return
				}
			} else if !disk.OwnedIndexSeeded() && time.Since(lastNote) >= walletSeedWaitNote {
				lastNote = time.Now()
				applog.Line("wallet", fmt.Sprintf("chainstate coin walk waits for chainActive %d to reach the wallet history cursor %d", utxoTip, cursor))
			}
			if !sleep(walletReseedPoll) {
				return
			}
		}
	}()
}

func restoreWalletOwnedFromHistory(paths *rpc.DataPaths, disk *wallet.Disk, pkhVer, shVer byte) {
	if n, err := disk.RestoreOwnedFromHistory(paths.Utxo, pkhVer, shVer); err != nil {
		applog.Line("wallet", "owned coins from history: "+err.Error())
	} else if n > 0 {
		applog.Line("wallet", fmt.Sprintf("restored %d unspent wallet coin(s) from history that the owned index was missing", n))
	}
	rpc.RefreshWalletUtxoCache(paths, disk.TrackedScripts())
	ui.InvalidateWalletUtxoRows()
}

func seedWalletOwnedFromChainstate(ctx context.Context, paths *rpc.DataPaths, disk *wallet.Disk) bool {
	utxo := paths.Utxo
	utxoTip := utxo.TipHeight()
	scripts := disk.TrackedScripts()
	applog.Line("wallet", fmt.Sprintf("chainstate coin walk at height %d for %d wallet script(s); owned index is not checked against chainstate", utxoTip, len(scripts)))
	start := time.Now()
	rows, err := rpc.WalletConfirmedUTXORowsFromChainstate(paths, scripts)
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if err != nil {
		applog.Line("wallet", "chainstate coin walk: "+err.Error()+" (retried later)")
		return false
	}
	if err := disk.SeedOwnedCoinsFromUtxoRows(rows); err != nil {
		applog.Line("wallet", "chainstate coin seed: "+err.Error())
		return false
	}
	if _, err := disk.DropOwnedMissingFromChainstate(utxo); err != nil {
		applog.Line("wallet", "chainstate coin seed reconcile: "+err.Error())
	}
	rpc.RefreshWalletUtxoCache(paths, scripts)
	ui.InvalidateWalletUtxoRows()
	applog.Line("wallet", fmt.Sprintf("chainstate coin walk found %d wallet coin(s) in %s; owned index now holds %d",
		len(rows), time.Since(start).Round(time.Second), len(disk.OwnedUTXORows())))
	return true
}
