// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"

	"dogego/applog"
	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

// utxoSnapshotLoadPending is true while the deferred utxo.cache load is still running.
// An empty in-memory cache must not ConnectBlock from genesis or overwrite the on-disk snapshot.
var utxoSnapshotLoadPending atomic.Bool

// SetUtxoSnapshotLoadPending arms/disarms ConnectBlock until the startup snapshot is adopted.
func SetUtxoSnapshotLoadPending(pending bool) {
	utxoSnapshotLoadPending.Store(pending)
}

// UtxoSnapshotLoadPending reports whether ConnectBlock must wait for utxo.cache.
func UtxoSnapshotLoadPending() bool {
	return utxoSnapshotLoadPending.Load()
}

// utxoSnapshotBodyMargin allows a small connect lag between stored bodies and UTXO tip.
const utxoSnapshotBodyMargin = 32

// utxoStartupConnectNeeded reports whether startup should run SyncUtxoCache after loading utxo.cache.
func utxoStartupConnectNeeded(bs *BlockStoreCtx, utxo *store.UtxoCache) bool {
	if UtxoSnapshotLoadPending() {
		return false
	}
	if utxo == nil || utxo.TipHeight() < 0 {
		return true
	}
	if bs == nil {
		return false
	}
	if ShouldDeferConnectForBodyDownload(bs) {
		return false
	}
	cont := bs.ContiguousRawHeight()
	if cont < 0 {
		return true
	}
	return utxo.TipHeight() < cont
}

// BodiesAlignedForUtxoSnapshot reports whether on-disk raw bodies cover the UTXO tip
// closely enough to persist utxo.cache (prevents snapshot-ahead-of-bodies restart loops).
func BodiesAlignedForUtxoSnapshot(bs *BlockStoreCtx, utxo *store.UtxoCache) bool {
	if utxo == nil || utxo.TipHeight() < 0 {
		return false
	}
	if bs == nil {
		return true
	}
	cont := bs.ContiguousRawHeight()
	if cont < 0 {
		return false
	}
	return utxo.TipHeight() <= cont+utxoSnapshotBodyMargin
}

// shouldSkipUtxoSnapshotDowngrade reports when persisting would replace a higher on-disk snapshot
// with a lower replay tip (e.g. after quarantine + connect restart from genesis).
func shouldSkipUtxoSnapshotDowngrade(path string, newTip int64) bool {
	if path == "" || newTip < 0 {
		return false
	}
	diskTip, err := store.ReadUtxoSnapshotDiskTip(path)
	if err != nil || diskTip < 0 {
		return false
	}
	const downgradeMargin = 256
	return newTip+downgradeMargin < diskTip
}

// PersistUtxoSnapshotIfAligned writes utxo.cache only when stored bodies cover the UTXO tip.
func PersistUtxoSnapshotIfAligned(bs *BlockStoreCtx, utxo *store.UtxoCache, path string, reason string) error {
	if utxo == nil || path == "" || utxo.TipHeight() < 0 {
		return nil
	}
	if shouldSkipUtxoSnapshotDowngrade(path, utxo.TipHeight()) {
		diskTip, _ := store.ReadUtxoSnapshotDiskTip(path)
		applog.Line("utxo", "snapshot save skipped ("+reason+"): in-memory tip "+strconv.FormatInt(utxo.TipHeight(), 10)+
			" would downgrade on-disk tip "+strconv.FormatInt(diskTip, 10))
		return nil
	}
	if !BodiesAlignedForUtxoSnapshot(bs, utxo) {
		cont := int64(-1)
		if bs != nil {
			cont = bs.ContiguousRawHeight()
		}
		applog.Line("utxo", "snapshot save skipped ("+reason+"): bodies through "+strconv.FormatInt(cont, 10)+
			" lag UTXO tip "+strconv.FormatInt(utxo.TipHeight(), 10))
		return nil
	}
	if err := utxo.SaveSnapshot(path); err != nil {
		return err
	}
	durable := durableUtxoTipHeight(utxo)
	applog.Line("utxo", "saved utxo snapshot through height "+strconv.FormatInt(durable, 10)+" ("+reason+")")
	saveChainActiveManifestFor(bs, utxo, filepath.Dir(path))
	return nil
}

// durableUtxoTipHeight is the tip that survives a process kill: FlushedTipHeight
// for disk-backed chainstate, else in-memory tip (legacy utxo.cache file path).
func durableUtxoTipHeight(utxo *store.UtxoCache) int64 {
	if utxo == nil {
		return -1
	}
	if fh := utxo.FlushedTipHeight(); fh >= 0 {
		return fh
	}
	return utxo.TipHeight()
}

// saveChainActiveManifestFor records the durable UTXO tip (height, hash) and the
// stored-body frontier next to the chainstate so startup can confirm alignment.
// Never writes an in-memory tip that has not been flushed to disk.
func saveChainActiveManifestFor(bs *BlockStoreCtx, utxo *store.UtxoCache, chainRoot string) {
	if utxo == nil || chainRoot == "" {
		return
	}
	tip := durableUtxoTipHeight(utxo)
	if tip < 0 {
		return
	}
	tipHash := ""
	cont := int64(-1)
	if bs != nil {
		cont = bs.ContiguousRawHeight()
		if bs.Journal != nil {
			if h80, err := bs.Journal.ReadHeaderAt(tip); err == nil && len(h80) >= 80 {
				tipHash = pow.BlockHashHex(h80)
			}
		}
	}
	_ = store.SaveChainActiveManifest(chainRoot, store.ChainActiveManifest{
		UtxoTipHeight:       tip,
		UtxoTipBlockHash:    tipHash,
		ContiguousRawHeight: cont,
	})
}

// ClampChainActiveManifestToDurableTip rewrites a stale/optimistic manifest down to
// the on-disk flushed tip after an unclean crash (Core: trust chainstate tip only).
func ClampChainActiveManifestToDurableTip(bs *BlockStoreCtx, utxo *store.UtxoCache, chainRoot string) {
	if utxo == nil || chainRoot == "" {
		return
	}
	durable := durableUtxoTipHeight(utxo)
	if durable < 0 {
		return
	}
	m, err := store.LoadChainActiveManifest(chainRoot)
	if err != nil || m == nil {
		saveChainActiveManifestFor(bs, utxo, chainRoot)
		return
	}
	if m.UtxoTipHeight <= durable {
		return
	}
	applog.Line("utxo", fmt.Sprintf(
		"chain connect checkpoint claimed tip %d but durable chainstate tip is %d - clamping (crash-safe)",
		m.UtxoTipHeight, durable))
	saveChainActiveManifestFor(bs, utxo, chainRoot)
}

// shouldPersistSyncCheckpoint returns true when rawblocks_sync.json should be flushed.
func shouldPersistSyncCheckpoint(cont int64, bs *BlockStoreCtx) bool {
	if cont < 0 {
		return false
	}
	if cont < 128 {
		return true
	}
	if bs != nil && cont < 50_000 && ShouldDeferConnectForBodyDownload(bs) {
		return cont%16 == 0
	}
	if bs != nil && bs.utxoAheadOfStoredBodies() {
		if bs.Utxo != nil && bs.Utxo.TipHeight() >= 0 {
			if remain := bs.Utxo.TipHeight() - cont; remain > 0 && remain <= 64 {
				return true
			}
		}
		return cont%16 == 0
	}
	return cont%64 == 0
}

// ShouldPreserveContiguousCache reports when header recovery must not wipe monotonic body
// coverage during forward block IBD or UTXO-snapshot body replay.
func ShouldPreserveContiguousCache(bs *BlockStoreCtx) bool {
	if bs == nil {
		return false
	}
	if bs.utxoAheadOfStoredBodies() {
		return true
	}
	if BodiesBehindHeaders(bs) && bs.ContiguousRawHeight() >= 512 {
		return true
	}
	return false
}

// MaybeResetContiguousAfterHeaderRewind refreshes or resets cached body coverage after a header
// journal rewind. During forward body IBD, never drops cached progress to a genesis scan.
func MaybeResetContiguousAfterHeaderRewind(bs *BlockStoreCtx) {
	if bs == nil {
		return
	}
	if ShouldPreserveContiguousCache(bs) {
		return
	}
	bs.ResetContiguousTip()
}

// UtxoReplayTargetHeight is the body replay finish line: in-memory UTXO tip when set, else disk meta.
func UtxoReplayTargetHeight(bs *BlockStoreCtx, utxo *store.UtxoCache, diskTip int64) int64 {
	if utxo != nil && utxo.TipHeight() >= 0 {
		return utxo.TipHeight()
	}
	if diskTip >= 0 {
		if bs != nil {
			cont := bs.ContiguousRawHeight()
			if cont >= 0 && diskTip > cont+utxoSnapshotBodyMargin {
				return cont
			}
		}
		return diskTip
	}
	if bs != nil {
		return bs.ContiguousRawHeight()
	}
	return -1
}

// utxoChainstateBudgetBytes is the dbcache working-set budget handed to the chainstate
// at open time; run.go refines it once the effective dbcache is known (SetBudgetBytes).
var utxoChainstateBudgetBytes atomic.Int64

// SetUtxoChainstateBudgetMB records the dbcache budget used when the chainstate opens.
func SetUtxoChainstateBudgetMB(mb int) {
	if mb <= 0 {
		utxoChainstateBudgetBytes.Store(0)
		return
	}
	utxoChainstateBudgetBytes.Store(int64(mb) << 20)
}

// LoadUtxoSnapshotAtStartup opens the disk-backed chainstate under chainDir. A legacy
// utxo.cache file (RAM snapshot format) is streamed into the chainstate once and then
// removed. An interrupted multi-batch flush is replayed from stored bodies before the
// cache is handed out. Fabricated legacy saves (high tip, no coins, no bodies) are quarantined.
func LoadUtxoSnapshotAtStartup(path, chainDir string, j *store.HeaderJournal, raw *store.RawBlockStore, net chain.Network) (*store.UtxoCache, bool, error) {
	store.SetBootStatus(store.BootStatus{
		Stage:  "utxo",
		File:   store.UtxoChainstateDirName,
		Detail: "Opening chainstate…",
	})
	if chainDir == "" && path != "" {
		chainDir = filepath.Dir(path)
	}
	if chainDir == "" {
		return store.NewUtxoCache(), false, nil
	}
	utxo, quarantined, err := store.OpenUtxoCache(chainDir, utxoChainstateBudgetBytes.Load())
	if err != nil {
		return nil, quarantined, err
	}
	if quarantined {
		applog.Line("utxo", "quarantined unreadable chainstate; rebuilding from stored bodies")
	}
	if reindexChainstatePending.Swap(false) {
		store.SetBootStatus(store.BootStatus{
			Stage:  "utxo",
			File:   store.UtxoChainstateDirName,
			Detail: "Rebuilding chainstate from stored blocks…",
		})
		wipeChainstateForReindex(utxo, chainDir, path)
		return utxo, true, nil
	}
	if from, to, ok := utxo.PendingReplayRange(); ok {
		store.SetBootStatus(store.BootStatus{
			Stage:  "utxo",
			File:   store.UtxoChainstateDirName,
			Detail: fmt.Sprintf("Recovering chainstate · rolling back to height %d", from),
			Ready:  false,
		})
		if utxo.HasFlushUndo() {
			// Core path: undo restores the last consistent UTXO, then connect
			// replays only from+1..to. Replaying on top of a partial flush cannot
			// restore coins that flush already deleted.
			applog.Line("utxo", fmt.Sprintf("chainstate flush was interrupted between heights %d and %d; rolling back to %d with undo", from, to, from))
			if rerr := utxo.RollbackFlushUndo(); rerr != nil {
				applog.Line("utxo", "chainstate undo rollback failed ("+rerr.Error()+"); re-applying stored bodies")
				if rerr = utxo.ReplayPendingRange(j, raw); rerr != nil {
					applog.Line("utxo", "chainstate recovery failed ("+rerr.Error()+"); rebuilding chainstate from genesis")
					utxo.Reset()
					quarantined = true
				}
			} else {
				applog.Line("utxo", fmt.Sprintf("chainstate rolled back to height %d; reconnecting stored blocks", utxo.TipHeight()))
			}
		} else {
			applog.Line("utxo", fmt.Sprintf("chainstate flush was interrupted between heights %d and %d; re-applying stored bodies (no undo file)", from, to))
			if rerr := utxo.ReplayPendingRange(j, raw); rerr != nil {
				applog.Line("utxo", "chainstate recovery failed ("+rerr.Error()+"); rebuilding chainstate from genesis")
				utxo.Reset()
				quarantined = true
			} else {
				applog.Line("utxo", fmt.Sprintf("chainstate recovered through height %d", utxo.TipHeight()))
			}
		}
	}
	if utxo.TipHeight() >= 0 {
		// Chainstate already populated: a leftover utxo.cache is stale; keep the newer of
		// the two by tip so a downgrade never silently wins.
		if legacyTip, _, lerr := readLegacyUtxoSnapshotTip(path); lerr == nil && legacyTip > utxo.TipHeight() {
			applog.Line("utxo", fmt.Sprintf("legacy utxo.cache (tip %d) is ahead of chainstate (tip %d); importing it", legacyTip, utxo.TipHeight()))
			utxo.Reset()
		} else {
			if _, serr := os.Stat(path); serr == nil {
				_ = store.QuarantineUtxoSnapshot(path, "superseded")
			}
			return utxo, quarantined, nil
		}
	}
	legacyLoaded, legacyQuarantined, err := importLegacyUtxoSnapshot(utxo, path, chainDir, j, raw, net)
	if err != nil {
		return nil, quarantined || legacyQuarantined, err
	}
	if legacyLoaded {
		return utxo, quarantined, nil
	}
	return utxo, quarantined || legacyQuarantined, nil
}

// readLegacyUtxoSnapshotTip reads the utxo.cache header; tip -1 when the file is absent.
func readLegacyUtxoSnapshotTip(path string) (tip int64, count uint64, err error) {
	if path == "" {
		return -1, 0, nil
	}
	if _, serr := os.Stat(path); serr != nil {
		return -1, 0, nil
	}
	return store.ReadUtxoSnapshotTipAndCount(path)
}

// importLegacyUtxoSnapshot moves a RAM-format utxo.cache into the Pebble chainstate.
// Returns loaded=true when coins were imported.
func importLegacyUtxoSnapshot(utxo *store.UtxoCache, path, chainDir string, j *store.HeaderJournal, raw *store.RawBlockStore, net chain.Network) (loaded bool, quarantined bool, err error) {
	if path == "" {
		return false, false, nil
	}
	if chainDir != "" {
		if tip, from, err := store.TryRestoreBestQuarantinedUtxoSnapshot(chainDir); err != nil {
			applog.Line("utxo", "stale snapshot restore: "+err.Error())
		} else if tip >= 0 && from != "" {
			applog.Line("utxo", fmt.Sprintf("restored quarantined utxo.cache through height %d from %s", tip, from))
		}
		if n, err := store.PurgeStaleUtxoSnapshotTemps(chainDir); err != nil {
			applog.Line("utxo", "utxo.cache.tmp purge: "+err.Error())
		} else if n > 0 {
			applog.Line("utxo", "removed stale utxo.cache.tmp")
		}
	}
	if _, serr := os.Stat(path); serr != nil {
		return false, false, nil
	}
	cp, err := store.LoadRawBlockSyncCheckpoint(chainDir)
	if err != nil {
		return false, false, err
	}
	diskTip, _, metaErr := readLegacyUtxoSnapshotTip(path)
	if metaErr != nil {
		if qerr := store.QuarantineUtxoSnapshot(path, "corrupt"); qerr != nil {
			applog.Line("utxo", "quarantine corrupt utxo.cache meta: "+qerr.Error())
		} else {
			applog.Line("utxo", "quarantined unreadable utxo.cache ("+metaErr.Error()+")")
		}
		return false, true, nil
	}
	if diskTip < 0 {
		return false, false, nil
	}
	if shouldQuarantineFabricatedUtxoSnapshot(diskTip, path, cp.ContiguousRawHeight, j, raw, net) {
		if err := store.QuarantineUtxoSnapshot(path, "bodies_missing"); err != nil {
			applog.Line("utxo", "quarantine misaligned utxo.cache: "+err.Error())
		} else {
			measured := measureStartupBodyContiguous(j, raw, net, cp.ContiguousRawHeight)
			applog.Line("utxo", fmt.Sprintf("quarantined fabricated utxo.cache (disk tip %d, bodies through %d, checkpoint %d)",
				diskTip, measured, cp.ContiguousRawHeight))
			return false, true, nil
		}
	}
	store.SetBootStatus(store.BootStatus{
		Stage:  "utxo",
		File:   filepath.Base(path),
		Detail: "Moving UTXO snapshot into disk chainstate…",
	})
	n, err := utxo.ImportLegacySnapshot(path)
	if err != nil {
		if qerr := store.QuarantineUtxoSnapshot(path, "corrupt"); qerr != nil {
			applog.Line("utxo", "quarantine corrupt utxo.cache: "+qerr.Error())
			return false, false, err
		}
		applog.Line("utxo", "quarantined corrupt utxo.cache ("+err.Error()+"); chainstate rebuilds from stored bodies")
		utxo.Reset()
		return false, true, nil
	}
	applog.Line("utxo", fmt.Sprintf("migrated utxo.cache into chainstate: %d outputs through height %d (utxo.cache removed)", n, utxo.TipHeight()))
	return true, false, nil
}

func measureStartupBodyContiguous(j *store.HeaderJournal, raw *store.RawBlockStore, net chain.Network, seed int64) int64 {
	if j == nil || raw == nil {
		return -1
	}
	return store.MeasureContiguousBodiesOnDisk(j, raw, net, seed, 16_384)
}

// shouldQuarantineFabricatedUtxoSnapshot rejects test/bogus snapshots (huge tip, empty coin map,
// almost no stored bodies). Normal UTXO-ahead replay snapshots are never quarantined.
func shouldQuarantineFabricatedUtxoSnapshot(diskTip int64, path string, checkpointCont int64, j *store.HeaderJournal, raw *store.RawBlockStore, net chain.Network) bool {
	if diskTip < 0 {
		return false
	}
	_, coinCount, err := store.ReadUtxoSnapshotTipAndCount(path)
	if err != nil {
		return false
	}
	// Real replay snapshots carry chainstate from connect; fabricated test saves do not.
	if diskTip >= 512 && coinCount >= 8 {
		return false
	}
	measured := measureStartupBodyContiguous(j, raw, net, checkpointCont)
	if measured >= 0 && diskTip <= measured+utxoSnapshotBodyMargin {
		return false
	}
	if j != nil && raw != nil && store.HasStoredBodyAtHeight(j, raw, diskTip, net) {
		return false
	}
	if diskTip > measured+utxoSnapshotBodyMargin && measured < 256 && coinCount <= 1 {
		return true
	}
	return false
}
