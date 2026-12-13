// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"dogego/applog"
	"dogego/pow"
	"dogego/store"
)

// TruncateChainToHeight removes headers above keepThrough and prunes raw blocks, tx index, and UTXO state.
func TruncateChainToHeight(j *store.HeaderJournal, aux *store.HeaderAuxJournal, bs *BlockStoreCtx, keepThrough int64) error {
	return withHeaderChainWriteErr(func() error {
		return truncateChainToHeightLocked(j, aux, bs, keepThrough)
	})
}

func truncateChainToHeightLocked(j *store.HeaderJournal, aux *store.HeaderAuxJournal, bs *BlockStoreCtx, keepThrough int64) error {
	if j == nil {
		return fmt.Errorf("truncate: nil journal")
	}
	j.ReconcileCountCacheFromDisk()
	tipH, err := j.TipHeight()
	if err != nil {
		return err
	}
	if keepThrough >= tipH {
		return nil
	}
	var raw *store.RawBlockStore
	var txIx *store.TxIndex
	contiguous := int64(-1)
	if bs != nil {
		raw = bs.Raw
		txIx = bs.TxIndex
		contiguous = bs.ContiguousRawHeight()
		// Never chop headers that already have contiguous bodies on disk (live:
		// auxpow/bad-nBits recovery rewound 6.38M → 371336 while bodies stayed),
		// unless it is a small near-tip rewind (reorg or bad block linkage at tip).
		if contiguous >= 0 && keepThrough < contiguous && contiguous-keepThrough > maxTipRewindWithBodies {
			applog.Line("headers", fmt.Sprintf("truncate refused: keepThrough %d is below contiguous bodies %d (tip %d) - rotate peers instead of deleting covered headers",
				keepThrough, contiguous, tipH))
			return fmt.Errorf("truncate: refuse keepThrough %d below contiguous bodies %d", keepThrough, contiguous)
		}
		if bs.OnChainTruncating != nil {
			// CollectDisconnectedTxRaws (mempool resurrect) must run here via OnChainTruncating
			// before PruneChainDataAboveHeight drops bodies.
			bs.OnChainTruncating(keepThrough)
		}
	}
	purgeGenesis := shouldPurgeBodiesOnHeaderRewind(tipH, keepThrough, contiguous)
	dropIDs := make([][32]byte, 0, tipH-keepThrough)
	if !purgeGenesis && (raw != nil || txIx != nil) {
		for h := keepThrough + 1; h <= tipH; h++ {
			h80, rerr := j.ReadHeaderAt(h)
			if rerr != nil {
				break
			}
			dropIDs = append(dropIDs, pow.BlockHashLE(h80))
		}
	}
	// Read the chainstate tip bodies now: the prune below deletes them, and a short
	// reorg must undo them in place rather than replay the chain from genesis.
	var tipBodies [][]byte
	if bs != nil && bs.Utxo != nil && raw != nil {
		if utxoTip := bs.Utxo.TipHeight(); utxoTip > keepThrough && utxoTip <= tipH {
			tipBodies = loadTipBodiesForDisconnect(j, raw, keepThrough, utxoTip)
		}
	}
	// Truncate headers before raw.Has / UTXO rebuild. Those load locators.jnl and can
	// hold recovery for minutes while dedicated getheaders still uses the corrupt tip
	// (live: rewind to 6383644 logged, getheaders still at 6383645, peer EOF).
	if err := j.TruncateToHeight(keepThrough); err != nil {
		return err
	}
	if purgeGenesis && raw != nil {
		if n, err := store.PruneChainDataAboveHeight(j, raw, txIx, 0); err != nil {
			return fmt.Errorf("truncate purge bodies: %w", err)
		} else if n > 0 {
			applog.Line("headers", fmt.Sprintf("truncate: dropped %d raw block(s) above genesis (header rewind with corrupt/partial bodies)", n))
			bs.ResetContiguousTip()
		}
	} else {
		removed := 0
		for _, id := range dropIDs {
			// Tx index first (needs the stored payload), O(block) not O(whole index).
			if txIx != nil {
				if err := store.PruneTxIndexForBlock(raw, txIx, id); err != nil {
					return fmt.Errorf("truncate prune tx index: %w", err)
				}
			}
			if raw != nil {
				if err := raw.Remove(id); err != nil && !os.IsNotExist(err) {
					return fmt.Errorf("truncate prune raw: %w", err)
				}
				removed++
			}
		}
		if removed > 0 {
			applog.Line("headers", fmt.Sprintf("truncate: pruned %d raw block(s) above height %d", removed, keepThrough))
		}
	}
	if bs != nil && contiguous > keepThrough {
		bs.ClampContiguousToHeight(keepThrough)
	}
	if bs != nil && bs.Journal != nil {
		chainDir := filepath.Dir(bs.Journal.Path())
		probe := keepThrough + 1
		if probe < 0 {
			probe = 0
		}
		if err := store.SaveRawBlockSyncCheckpoint(chainDir, store.RawBlockSyncCheckpoint{NextProbeHeight: probe}); err != nil {
			applog.Line("block", "truncate checkpoint: "+err.Error())
		}
	}
	if bs != nil && bs.ChainWork != nil {
		bs.ChainWork.Invalidate()
		bs.ChainWork.Warm(j)
	}
	if aux != nil {
		want := keepThrough + 1
		if err := aux.EnsureRecordCount(want); err != nil {
			return fmt.Errorf("truncate aux: %w", err)
		}
	}
	if bs != nil && bs.Utxo != nil {
		utxoTip := bs.Utxo.TipHeight()
		if utxoTip > keepThrough {
			// Block undo first: it needs no bodies. The header at a disconnected
			// height may already belong to a competing block (live: a fork reorg
			// left chainActive one block above the journal, its body was pruned,
			// and the silent fallback replayed 6.4M blocks from genesis).
			err := bs.Utxo.DisconnectTipFromUndo(keepThrough)
			if err == nil {
				applog.Line("utxo", fmt.Sprintf("truncate: disconnected %d block(s) from block undo, chainstate tip %d -> %d", utxoTip-keepThrough, utxoTip, keepThrough))
			} else if len(tipBodies) > 0 {
				undoErr := err
				if err = bs.disconnectUtxoTip(tipBodies, keepThrough); err != nil {
					err = fmt.Errorf("undo: %v; bodies: %w", undoErr, err)
				} else {
					applog.Line("utxo", fmt.Sprintf("truncate: disconnected %d block(s), chainstate tip %d -> %d", utxoTip-keepThrough, utxoTip, keepThrough))
				}
			} else {
				err = fmt.Errorf("undo: %v; bodies for %d..%d are not stored under the current headers", err, keepThrough+1, utxoTip)
			}
			if err != nil {
				applog.Line("utxo", fmt.Sprintf("truncate: cannot disconnect chainstate %d..%d (%v); replaying chainstate from genesis", keepThrough+1, utxoTip, err))
				err = bs.RebuildUtxoThrough(keepThrough)
			}
			if err != nil {
				applog.Line("utxo", "truncate rebuild: "+err.Error())
			} else if bs.Journal != nil {
				chainDir := filepath.Dir(bs.Journal.Path())
				if err := bs.Utxo.SaveSnapshot(store.UtxoSnapshotPath(chainDir)); err != nil {
					applog.Line("utxo", "truncate snapshot save: "+err.Error())
				}
			}
		} else {
			applog.Line("utxo", fmt.Sprintf("truncate: UTXO tip %d already at or below header keep %d; skip rebuild", utxoTip, keepThrough))
		}
	}
	if bs != nil {
		if bs.onWalletChainRewound != nil {
			if err := bs.onWalletChainRewound(keepThrough); err != nil {
				applog.Line("wallet", fmt.Sprintf("rewind hook through %d: %v", keepThrough, err))
			}
		}
		if n, err := bs.PurgeInadequateRawBodies(); err != nil {
			applog.Line("block", "truncate purge stubs: "+err.Error())
		} else if n > 0 {
			applog.Line("block", fmt.Sprintf("truncate: removed %d undersized raw block stub(s)", n))
		}
		if bs.Raw != nil {
			// Bundled layout probes every blk*.dat record header (minutes on a full
			// mainnet store). It only refreshes a count cache, so never do it under the
			// header chain write lock - that froze getheaders after every rewind.
			raw := bs.Raw
			go raw.ReconcileCountCacheFromDisk()
		}
		if bs.OnChainTruncated != nil {
			keep := keepThrough
			fn := bs.OnChainTruncated
			// Run after headerChainWriteMu is released (ApplyHeadersMessage holds it during bad nBits rewind).
			time.AfterFunc(0, func() { fn(keep) })
		}
	}
	return nil
}
