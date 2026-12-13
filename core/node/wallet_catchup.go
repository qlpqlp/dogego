// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/rpc"
	"dogego/store"
	"dogego/wallet"
)

const (
	// walletCatchUpPollInterval retries history indexing once bodies cover the tip.
	walletCatchUpPollInterval = 5 * time.Second
	// walletCatchUpDeferLogInterval avoids flooding the console with the same wait line.
	walletCatchUpDeferLogInterval = 2 * time.Minute
	// walletCatchUpBodyLagTolerance lets history scan run while the last few bodies are
	// still in flight at the tip. Demanding an exact match meant one missing body - or
	// simply the next block arriving mid-scan - stalled wallet history indefinitely.
	// Used for exclusive-disk ownership once the scan is allowed to run.
	walletCatchUpBodyLagTolerance int64 = 32
	// walletCatchUpScanGap is how far stored bodies may trail headers before history
	// scan waits. A sleep/resume gap of a few hundred blocks is already on the way;
	// waiting for it to shrink to the tolerance left the wallet idle while each new
	// body trickled in. Deep body IBD (far past this) still waits.
	walletCatchUpScanGap int64 = 2016
	// walletCatchUpFailForwardMaxGap bounds fail-forward to the tip region. A multi-million
	// gap is ordinary body IBD and must keep waiting; a few hundred blocks that stopped
	// moving is a stuck frontier the wallet should not wait on.
	walletCatchUpFailForwardMaxGap int64 = 2016
	// walletCatchUpBodyStallAfter is how long the contiguous tip may sit frozen before
	// history scans the heights that are already on disk.
	walletCatchUpBodyStallAfter = 3 * time.Minute
	// indexWalletFirstStallTimeout bounds wallet-first ordering. A wallet that cannot
	// advance must not freeze txindex and BIP158 filter catch-up forever.
	indexWalletFirstStallTimeout = 5 * time.Minute
	// walletScanMinChunksBeforeYield guarantees each scan pass commits real progress
	// before it may yield for tip-follow (chunks are walletScanPersistHeights blocks).
	walletScanMinChunksBeforeYield = 8
)

var (
	walletCatchUpOwnsDisk atomic.Bool
	walletCatchUpLoopOnce sync.Once
	walletDeferLogMu      sync.Mutex
	lastWalletDeferMsg    string
	lastWalletDeferAt     time.Time
)

// walletCatchUpStuck tracks a history height that keeps failing so catch-up can
// advance past it after a few tries instead of showing "Scanning wallet history"
// forever (Core fail-forward on a single unreadable block).
var walletCatchUpStuck struct {
	mu    sync.Mutex
	start int64
	fails int
}

const walletCatchUpStuckFailLimit = 3

// walletCatchUpWaitForUnlock is true when the scan cannot checkpoint because
// the encrypted wallet has no session key. Skipping the height would mark
// blocks as indexed without reading them.
func walletCatchUpWaitForUnlock(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, wallet.ErrEncryptedSessionMissing) || errors.Is(err, wallet.ErrWalletLocked) {
		return true
	}
	return strings.Contains(err.Error(), wallet.ErrEncryptedSessionMissing.Error())
}

// walletCatchUpFailForwardStuckHeight advances the scan cursor past start when
// the same height has failed walletCatchUpStuckFailLimit times in a row.
func walletCatchUpFailForwardStuckHeight(disk *wallet.Disk, start int64) bool {
	if disk == nil || start < 0 {
		return false
	}
	walletCatchUpStuck.mu.Lock()
	if walletCatchUpStuck.start == start {
		walletCatchUpStuck.fails++
	} else {
		walletCatchUpStuck.start = start
		walletCatchUpStuck.fails = 1
	}
	fails := walletCatchUpStuck.fails
	walletCatchUpStuck.mu.Unlock()
	if fails < walletCatchUpStuckFailLimit {
		return false
	}
	applog.Line("wallet", fmt.Sprintf(
		"history scan failed %d times at height %d; advancing cursor so the rest of the chain can be indexed",
		fails, start))
	if err := disk.AdvanceScanCursor(start); err != nil {
		applog.Line("wallet", "fail-forward cursor: "+err.Error())
		return false
	}
	walletCatchUpStuck.mu.Lock()
	walletCatchUpStuck.fails = 0
	walletCatchUpStuck.mu.Unlock()
	return true
}

// walletBodyProgress tracks contiguous body tip movement so history scan can tell a
// body gap that is closing from one that nobody is closing.
var walletBodyProgress struct {
	mu     sync.Mutex
	height int64
	at     time.Time
}

// walletCatchUpNoteBodyProgress records the contiguous tip and returns how long it has
// been frozen. Must be called on every gate evaluation so the timer stays honest.
func walletCatchUpNoteBodyProgress(contiguousRaw int64) time.Duration {
	now := time.Now()
	walletBodyProgress.mu.Lock()
	defer walletBodyProgress.mu.Unlock()
	if walletBodyProgress.at.IsZero() || contiguousRaw > walletBodyProgress.height {
		walletBodyProgress.height = contiguousRaw
		walletBodyProgress.at = now
		return 0
	}
	return now.Sub(walletBodyProgress.at)
}

// walletCatchUpShouldFailForward is true when bodies near the tip stopped advancing.
// Waiting longer cannot help, so history scans what the node already has on disk.
func walletCatchUpShouldFailForward(headerTip, contiguousRaw int64, frozenFor time.Duration) bool {
	if headerTip < 0 || contiguousRaw < 0 {
		return false
	}
	gap := headerTip - contiguousRaw
	if gap <= 0 || gap > walletCatchUpFailForwardMaxGap {
		return false
	}
	return frozenFor >= walletCatchUpBodyStallAfter
}

// WalletCatchUpOwnsDisk is true while the wallet history scan is reading stored bodies.
// ConnectBlock yields so this machine can finish wallet-first like a fresh IBD node.
func WalletCatchUpOwnsDisk() bool {
	return walletCatchUpOwnsDisk.Load()
}

// StartWalletCatchUpRescan runs an incremental wallet history scan over already-stored
// raw bodies when the wallet has fallen behind the contiguous tip.
// Does NOT call SyncUtxo / ConnectBlock - connect catch-up owns UTXO so IBD getdata
// and header tip-follow are not starved by a foreground UTXO replay.
func StartWalletCatchUpRescan(ctx context.Context, paths *rpc.DataPaths, j *store.HeaderJournal, raw *store.RawBlockStore, disk *wallet.Disk) {
	if paths == nil || disk == nil || j == nil || raw == nil {
		return
	}
	go runWalletCatchUpOnce(ctx, paths, j, raw, disk)
}

// ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip waits until stored bodies reach the
// header tip region (headers → blocks → wallet) so history scan stays off getdata during
// body IBD. The tolerance absorbs normal tip churn: blocks keep arriving while a scan
// runs, and an exact match is never true for long on a live chain.
func ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(headerTip, contiguousRaw int64) bool {
	if headerTip < 0 || contiguousRaw < 0 {
		return true
	}
	return headerTip-contiguousRaw > walletCatchUpScanGap
}

// errWalletScanYieldedForTipFollow stops an in-flight history scan so getheaders/getdata
// can catch the live network tip. The catch-up loop retries after the tip is current.
var errWalletScanYieldedForTipFollow = errors.New("wallet history scan yielded so headers can catch the live tip")

func walletCatchUpHeaderTip(j *store.HeaderJournal) int64 {
	if j == nil {
		return -1
	}
	tip, err := j.TipHeight()
	if err != nil {
		return -1
	}
	return tip
}

// walletCatchUpDeferReason explains why history scan is held. Empty means scan may run.
func walletCatchUpDeferReason(paths *rpc.DataPaths, j *store.HeaderJournal, contiguousRaw int64) string {
	// Soft rewind / bulk recover owns disk until chainstate is consistent again.
	if store.ChainstateRecoverOwnsDisk() {
		return "catch-up waiting for chainstate recovery"
	}
	// Deep chainstate connect (bodies already on disk, chainActive millions behind)
	// owns disk I/O. Wallet history waits so connect can finish Core-fast.
	if paths != nil && paths.Utxo != nil && contiguousRaw >= 0 {
		utxoTip := paths.Utxo.TipHeight()
		if utxoTip >= 0 && contiguousRaw-utxoTip > 8192 {
			return fmt.Sprintf("catch-up waiting for chainstate connect (lag %d)", contiguousRaw-utxoTip)
		}
	}
	// History is wallet-first near tip: do not wait for UTXO connect when lag is small.
	tip := walletCatchUpHeaderTip(j)
	frozenFor := walletCatchUpNoteBodyProgress(contiguousRaw)
	if ShouldDeferWalletCatchUpUntilBodiesNearHeaderTip(tip, contiguousRaw) {
		if walletCatchUpShouldFailForward(tip, contiguousRaw, frozenFor) {
			// Message stays identical while the frontier is stuck so the defer-log
			// debounce holds; it clears on its own once bodies move again.
			logWalletCatchUpDefer(fmt.Sprintf(
				"bodies frozen at %d for over %s; scanning stored history anyway",
				contiguousRaw, walletCatchUpBodyStallAfter))
			return ""
		}
		return fmt.Sprintf("catch-up waiting for bodies at header tip (headers %d, bodies %d)",
			tip, contiguousRaw)
	}
	// Local bodies already cover the journal. A peer lead (or a leftover rewind)
	// must not freeze history on heights we can read from disk.
	_ = paths
	return ""
}

func logWalletCatchUpDefer(msg string) {
	if msg == "" {
		return
	}
	walletDeferLogMu.Lock()
	defer walletDeferLogMu.Unlock()
	if msg == lastWalletDeferMsg && time.Since(lastWalletDeferAt) < walletCatchUpDeferLogInterval {
		return
	}
	lastWalletDeferMsg = msg
	lastWalletDeferAt = time.Now()
	applog.Line("wallet", msg)
}

// shouldDeferWalletCatchUpForLiveTip is true until bodies cover the header tip and that
// header tip is the live network (not a stale handshake height).
func shouldDeferWalletCatchUpForLiveTip(paths *rpc.DataPaths, j *store.HeaderJournal, contiguousRaw int64) bool {
	return walletCatchUpDeferReason(paths, j, contiguousRaw) != ""
}

// StartWalletCatchUpLoop periodically starts background history scans over stored
// contiguous bodies once headers and bodies are at the tip. Safe to call once at wire-up.
func StartWalletCatchUpLoop(ctx context.Context, paths *rpc.DataPaths, j *store.HeaderJournal, raw *store.RawBlockStore, disk *wallet.Disk) {
	if paths == nil || disk == nil || j == nil || raw == nil {
		return
	}
	walletCatchUpLoopOnce.Do(func() {
		startWalletCatchUpLoop(ctx, paths, j, raw, disk)
	})
}

func startWalletCatchUpLoop(ctx context.Context, paths *rpc.DataPaths, j *store.HeaderJournal, raw *store.RawBlockStore, disk *wallet.Disk) {
	if err := disk.KeepExistingHistory(); err != nil {
		applog.Line("wallet", "could not record that existing wallet history is kept: "+err.Error())
	}
	applog.Line("wallet", "background history catch-up loop started")
	var running atomic.Bool
	go func() {
		try := func() {
			if !running.CompareAndSwap(false, true) {
				return
			}
			defer running.Store(false)
			runWalletCatchUpOnce(ctx, paths, j, raw, disk)
		}
		try()
		t := time.NewTicker(walletCatchUpPollInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				try()
			}
		}
	}()
}

func walletCatchUpContiguous(paths *rpc.DataPaths, j *store.HeaderJournal, raw *store.RawBlockStore) int64 {
	// Prefer the live IBD/UI cache - ContiguousRawBodyHeight walks genesis->tip and can
	// stall for minutes on a mainnet-sized journal before the first scan log line.
	cont := int64(-1)
	if paths != nil && paths.ContiguousRawHeight != nil {
		cont = paths.ContiguousRawHeight()
	} else {
		tip, err := j.TipHeight()
		if err != nil || tip < 0 {
			return -1
		}
		// Only use the full walk on tiny journals (tests / fresh chains).
		if tip > 50_000 {
			return -1
		}
		walked, err := store.ContiguousRawBodyHeight(j, raw)
		if err != nil || walked < 0 {
			return -1
		}
		cont = walked
	}
	// Never scan raw files above the current header journal (rewind leftover).
	if tip := walletCatchUpHeaderTip(j); tip >= 0 && cont > tip {
		return tip
	}
	return cont
}

// walletCatchUpScanEnd is the last height history may read on this pass.
// UTXO cache can load past a conservative EffectiveContiguous floor after restart;
// those heights were already connected, so the bodies are on disk. A deep gap is
// still treated as body IBD and stays capped at contiguous.
func walletCatchUpScanEnd(cont, chainActive int64) int64 {
	if cont < 0 {
		return cont
	}
	if chainActive > cont && chainActive-cont <= walletCatchUpBodyLagTolerance {
		return chainActive
	}
	return cont
}

// refreshWalletOwnedCache writes wallet_utxo_scan.cache.json from the owned-coin
// index only. A chainstate walk here used to hold the catch-up goroutine.
func refreshWalletOwnedCache(paths *rpc.DataPaths, disk *wallet.Disk) {
	if paths == nil || disk == nil || paths.WalletOwnedUtxos == nil {
		return
	}
	rpc.RefreshWalletUtxoCache(paths, disk.TrackedScripts())
}

// walletFirstProgress tracks the wallet scan cursor so index ordering can be abandoned
// when the wallet is stuck rather than merely behind.
var walletFirstProgress struct {
	mu      sync.Mutex
	through int64
	at      time.Time
}

// ShouldDeferSecondaryIndexUntilWallet is true when a local wallet has not yet
// indexed stored contiguous bodies. txindex and BIP158 filter catch-up wait so
// wallet history stays ahead of full-node indexes (Core/btcd/ltcd order).
// The wait is bounded: a wallet whose cursor stops moving used to freeze both
// indexes permanently.
func ShouldDeferSecondaryIndexUntilWallet(walletThrough func() int64, cont int64) bool {
	if walletThrough == nil || cont < 0 {
		return false
	}
	through := walletThrough()
	if through >= cont {
		return false
	}
	now := time.Now()
	walletFirstProgress.mu.Lock()
	defer walletFirstProgress.mu.Unlock()
	if walletFirstProgress.at.IsZero() || through > walletFirstProgress.through {
		walletFirstProgress.through = through
		walletFirstProgress.at = now
		return true
	}
	return now.Sub(walletFirstProgress.at) < indexWalletFirstStallTimeout
}

func walletCatchUpConnectLag(paths *rpc.DataPaths, cont int64) int64 {
	if paths == nil || paths.Utxo == nil || cont < 0 {
		return 0
	}
	tip := paths.Utxo.TipHeight()
	if tip < 0 {
		return cont + 1
	}
	if cont <= tip {
		return 0
	}
	return cont - tip
}

// walletCatchUpApplyHistoryRewind rolls the scan cursor back to a queued height
// so the next pass reads those stored blocks again. The chain tip is left alone.
func walletCatchUpApplyHistoryRewind(disk *wallet.Disk) bool {
	if disk == nil {
		return false
	}
	cur := disk.MaxScannedBlockHeight()
	from, ok := disk.TakeHistoryRescan(cur)
	if !ok {
		return false
	}
	keep := from - 1
	applog.Line("wallet", fmt.Sprintf(
		"rewinding wallet history from %d to %d to rescan stored blocks", cur, keep))
	if err := disk.DisconnectBlocksAbove(keep); err != nil {
		applog.Line("wallet", "history rewind: "+err.Error())
		return true
	}
	if err := disk.MarkHDScriptsScanned(); err != nil {
		applog.Line("wallet", "history rescan mark: "+err.Error())
	}
	return true
}

// walletCatchUpRecoverRewoundCursor rolls the history cursor back to the local body tip.
// After a header rewind the cursor can sit above everything on disk, and scanning was
// skipped on every tick from then on: the wallet showed 100% indexed with no balance and
// never recovered. Only runs once bodies are at the tip, so ordinary IBD still waits.
func walletCatchUpRecoverRewoundCursor(paths *rpc.DataPaths, j *store.HeaderJournal, disk *wallet.Disk, cont int64) bool {
	if disk == nil || cont < 0 {
		return false
	}
	tip := walletCatchUpHeaderTip(j)
	if tip < 0 || tip-cont > walletCatchUpBodyLagTolerance {
		return false
	}
	max := disk.MaxScannedBlockHeight()
	if max <= cont {
		return false
	}
	applog.Line("wallet", fmt.Sprintf(
		"history cursor %d is above the local body tip %d after a rewind; rolling wallet scan back to %d",
		max, cont, cont))
	if err := disk.DisconnectBlocksAbove(cont); err != nil {
		applog.Line("wallet", "cursor rollback: "+err.Error())
		return false
	}
	refreshWalletOwnedCache(paths, disk)
	return true
}

func runWalletCatchUpOnce(ctx context.Context, paths *rpc.DataPaths, j *store.HeaderJournal, raw *store.RawBlockStore, disk *wallet.Disk) {
	select {
	case <-ctx.Done():
		return
	default:
	}
	// Wallet history can scan the validated best-header body chain before global
	// chainstate has replayed every historical block. It owns the disk while doing
	// so; ConnectBlock and the optional global indexes yield below.
	if walletCatchUpApplyHistoryRewind(disk) {
		return
	}
	chainActive := int64(-1)
	if paths != nil && paths.Utxo != nil {
		chainActive = paths.Utxo.TipHeight()
	}
	cont := walletCatchUpContiguous(paths, j, raw)
	if cont < 0 {
		applog.Line("wallet", "catch-up waiting for contiguous body height")
		return
	}
	if end := walletCatchUpScanEnd(cont, chainActive); end > cont {
		applog.Line("wallet", fmt.Sprintf(
			"history scan follows chainActive %d past contiguous %d", chainActive, cont))
		cont = end
	}
	walletThrough := disk.MaxScannedBlockHeight()
	if walletThrough >= cont {
		maybeReconcileWalletOwned(paths, disk, nil)
		return
	}
	if reason := walletCatchUpDeferReason(paths, j, cont); reason != "" {
		logWalletCatchUpDefer(reason)
		return
	}
	chunkFn := paths.WalletRescanBlocksThrough
	if chunkFn == nil && paths.WalletRescanBlocks != nil {
		// Legacy: one-shot full scan from cursor (still better than nothing).
		start := disk.MaxScannedBlockHeight() + 1
		if start < 0 {
			start = 0
		}
		if start > cont {
			return
		}
		applog.Line("wallet", fmt.Sprintf("background history scan from height %d through %d", start, cont))
		if err := paths.WalletRescanBlocks(start); err != nil {
			applog.Line("wallet", "catch-up rescan: "+err.Error())
		}
		return
	}
	if chunkFn == nil {
		return
	}

	start := disk.MaxScannedBlockHeight() + 1
	if start < 0 {
		start = 0
	}
	if start > cont {
		max := disk.MaxScannedBlockHeight()
		if walletCatchUpRecoverRewoundCursor(paths, j, disk, cont) {
			return // next tick rescans from the rolled-back cursor
		}
		// Bodies are still far below the cursor (ordinary IBD): waiting is correct here,
		// so skip quietly rather than spamming the console every couple of minutes.
		logWalletCatchUpDefer("catch-up skipped: indexed through " + strconv.FormatInt(max, 10) +
			", contiguous tip " + strconv.FormatInt(cont, 10) + " (history ahead of local chain after rewind; UTXO connect is separate)")
		return
	}

	// Exclusive disk only while getdata is still filling a large body gap.
	// With bodies already at the header tip, Core/btcd keep ConnectBlock running
	// while the wallet walks blk*.dat; monopolizing the disk froze both.
	headerTip := walletCatchUpHeaderTip(j)
	if headerTip >= 0 && cont >= 0 && headerTip-cont > walletCatchUpBodyLagTolerance {
		walletCatchUpOwnsDisk.Store(true)
		defer walletCatchUpOwnsDisk.Store(false)
	}

	setWalletScanning(true)
	defer setWalletScanning(false)

	select {
	case <-ctx.Done():
		return
	default:
	}
	// Gap-fill only: ConnectBlock already indexes live connects. This pass recovers
	// wallets whose cursor sits behind chainActive after import/restore/restart.
	applog.Line("wallet", fmt.Sprintf("recovery history scan %d..%d (chainActive %d)", start, cont, chainActive))
	if err := chunkFn(start, cont); err != nil {
		if errors.Is(err, errWalletScanYieldedForTipFollow) {
			applog.Line("wallet", "history scan paused so headers can catch the live tip")
			return
		}
		applog.Line("wallet", "catch-up chunk: "+err.Error())
		if wallet.IsWalletDBBusy(err) || walletCatchUpWaitForUnlock(err) {
			return
		}
		if walletCatchUpFailForwardStuckHeight(disk, start) {
			return
		}
		return
	}
	applog.Line("wallet", fmt.Sprintf("recovery history scan complete through %d", cont))
	maybeReconcileWalletOwned(paths, disk, nil)
	refreshWalletOwnedCache(paths, disk)
}
