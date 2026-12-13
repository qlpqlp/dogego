// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"fmt"

	"dogego/store"
)

type scannedTxJSON struct {
	TxID        string `json:"txid"`
	Category    string `json:"category"`
	Address     string `json:"address"`
	AmountKoinu int64  `json:"amount_koinu"`
	FeeKoinu    int64  `json:"fee_koinu,omitempty"`
	Vout        uint32 `json:"vout"`
	BlockHeight int64  `json:"block_height"`
}

// MaxScannedBlockHeight returns the highest block height in persisted scan history (-1 if none).
func (w *Disk) MaxScannedBlockHeight() int64 {
	if w == nil {
		return -1
	}
	// Prefer DB cursor without holding w.mu (withTxDB has its own lock; nested order matters).
	if h := w.maxScannedBlockHeightFromDB(); h >= 0 {
		return h
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var max int64 = -1
	for _, r := range w.scannedTx {
		if r.BlockHeight > max {
			max = r.BlockHeight
		}
	}
	return max
}

func (w *Disk) maxScannedBlockHeightLocked() int64 {
	if h := w.maxScannedBlockHeightFromDB(); h >= 0 {
		return h
	}
	var max int64 = -1
	for _, r := range w.scannedTx {
		if r.BlockHeight > max {
			max = r.BlockHeight
		}
	}
	return max
}

// SeedScannedTx replaces in-memory scan rows (tests and offline fixtures).
func (w *Disk) SeedScannedTx(rows []ScannedTx) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.scannedTx = append([]ScannedTx(nil), rows...)
	w.mu.Unlock()
}

// ListScannedTx returns block-scan history persisted from rescan.
func (w *Disk) ListScannedTx() []ScannedTx {
	if rows := w.listScannedTxFromDB(); len(rows) > 0 {
		return rows
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]ScannedTx, len(w.scannedTx))
	copy(out, w.scannedTx)
	return out
}

// priorReceiveRows returns confirmed receive rows strictly below beforeHeight.
func (w *Disk) priorReceiveRows(beforeHeight int64) []ScannedTx {
	all := w.ListScannedTx()
	if len(all) == 0 {
		return nil
	}
	out := make([]ScannedTx, 0, len(all)/2)
	for _, r := range all {
		if r.Category == "receive" && r.BlockHeight >= 0 && r.BlockHeight < beforeHeight {
			out = append(out, r)
		}
	}
	return out
}

// RescanBlocks scans raw blocks from startHeight through the contiguous tip and merges into wallet history.
func (w *Disk) RescanBlocks(j *store.HeaderJournal, raw *store.RawBlockStore, pkhVer, shVer byte, startHeight int64) error {
	cont, err := store.ContiguousRawBodyHeight(j, raw)
	if err != nil {
		return err
	}
	return w.RescanBlocksThrough(j, raw, pkhVer, shVer, startHeight, cont, nil)
}

// RescanBlocksReplacingOwned scans [startHeight, endHeight] and replaces the
// wallet's owned coins with what those stored blocks show.
func (w *Disk) RescanBlocksReplacingOwned(j *store.HeaderJournal, raw *store.RawBlockStore, pkhVer, shVer byte, startHeight, endHeight int64, yield func() error) error {
	return w.rescanBlocksThrough(j, raw, pkhVer, shVer, startHeight, endHeight, yield, true)
}

const (
	// walletScanPersistHeights writes the scan cursor this often so the Overview
	// Wallet bar moves during a long historical rescan (one 16k chunk looked frozen).
	walletScanPersistHeights int64 = 512
)

// RescanBlocksThrough scans [startHeight, endHeight] and advances the scan cursor to endHeight
// even when no wallet txs were found (so catch-up can make progress on empty ranges).
// yield, when set, runs before each persist window so callers can pause for header tip-follow.
func (w *Disk) RescanBlocksThrough(j *store.HeaderJournal, raw *store.RawBlockStore, pkhVer, shVer byte, startHeight, endHeight int64, yield func() error) error {
	return w.rescanBlocksThrough(j, raw, pkhVer, shVer, startHeight, endHeight, yield, false)
}

func (w *Disk) rescanBlocksThrough(j *store.HeaderJournal, raw *store.RawBlockStore, pkhVer, shVer byte, startHeight, endHeight int64, yield func() error, replaceOwned bool) error {
	tracked := w.TrackedScripts()
	filters := w.blockFilterIndex()
	// The blk*.dat walk only saves locator lookups. Its height label is a record
	// count, which drifts from the chain wherever append order differs from
	// height order, so a record is used only when its hash is the header hash.
	// A miss repositions through the block locator; after a few misses every
	// height goes through raw.Get.
	var seq *store.ContiguousSeq
	seqMisses, seqHits := 0, 0
	const seqMaxMisses = 64
	defer func() {
		if seq != nil {
			seq.Close()
		}
	}()
	bodies := func(h int64, want [32]byte) ([]byte, error) {
		if seq != nil && seq.NextHeight() != h {
			seq.Close()
			seq = nil
		}
		if seq == nil && seqMisses < seqMaxMisses {
			if s, err := raw.OpenContiguousSeqIfLocated(h, want); err == nil {
				seq = s
			} else {
				seqMisses++
			}
		}
		if seq != nil {
			_, hash, body, err := seq.Next()
			if err == nil && hash == want {
				if seqHits++; seqHits%256 == 0 && seqMisses > 0 {
					seqMisses--
				}
				return body, nil
			}
			seq.Close()
			seq = nil
			seqMisses++
		}
		return raw.Get(want)
	}
	// Incremental tip catch-up already has owned coins in memory. Reloading every
	// historical receive from wallet.db just to walk a few hundred new blocks made
	// a near-tip gap look stuck (Phase 1 sitting on the last persisted cursor).
	// That clone is the full unspent set, so spends and change in this range have
	// to be saved. Discarding it left a spent coin in the balance after history
	// had already recorded the change.
	var st *scanState
	clonedOwned := false
	if !replaceOwned && startHeight > 0 && w.HasOwnedCoins() {
		st = newScanState(tracked, pkhVer, shVer, nil)
		st.owned = w.cloneOwnedWalletCoins()
		clonedOwned = true
	} else {
		prior := w.ListScannedTx()
		var receives []ScannedTx
		for _, r := range prior {
			if r.Category == "receive" && r.BlockHeight >= 0 && r.BlockHeight < startHeight {
				receives = append(receives, r)
			}
		}
		st = newScanState(tracked, pkhVer, shVer, receives)
		applyStoredSpends(st.owned, prior, startHeight, w.LookupTxHex)
		if err := dropOwnedAbsentFromChainstate(st.owned, w.chainstateView()); err != nil {
			return err
		}
	}
	for from := startHeight; from <= endHeight; {
		if yield != nil {
			if err := yield(); err != nil {
				return err
			}
		}
		to := from + walletScanPersistHeights - 1
		if to > endHeight {
			to = endHeight
		}
		hexByID := make(map[string]string)
		rows, err := scanBlocksWithState(j, raw, st, from, to, hexByID, bodies, filters)
		if err != nil {
			return err
		}
		w.mu.Lock()
		w.mergeScannedFromHeightLocked(from, rows)
		var saveErr error
		if len(rows) > 0 {
			// Core tops up its keypool while rescanning, so a seed used past
			// the lookahead is followed from the next blocks on.
			st.addScripts(w.topUpImportedHDLocked(rowAddressLookup(rows)))
			saveErr = w.saveLocked()
		}
		w.mu.Unlock()
		if saveErr != nil {
			return saveErr
		}
		if err := w.persistScannedMergeToDBThrough(from, to, rows, hexByID); err != nil {
			return err
		}
		from = to + 1
	}
	// Core keeps wallet UTXOs from the blocks it scanned. This set is the same
	// view, so a coin above chainActive is visible without walking every output
	// in the global UTXO database.
	if clonedOwned {
		if err := w.replaceOwnedFromClonedScan(st.owned); err != nil {
			return err
		}
	} else if replaceOwned {
		owned, err := w.addOwnedHeldByChainstate(st.owned)
		if err != nil {
			return err
		}
		if err := w.replaceOwnedFromScanForce(owned); err != nil {
			return err
		}
	} else if err := w.replaceOwnedFromScan(st.owned); err != nil {
		return err
	}
	// History can record a change while the saved unspent list still holds the
	// parent. Chainstate is the check for coins it has already passed.
	if _, err := w.DropOwnedMissingFromChainstate(w.chainstateView()); err != nil {
		return err
	}
	return nil
}

func (w *Disk) loadScannedTx(rows []scannedTxJSON) {
	w.scannedTx = w.scannedTx[:0]
	for _, r := range rows {
		if r.TxID == "" {
			continue
		}
		w.scannedTx = append(w.scannedTx, ScannedTx{
			TxID: r.TxID, Category: r.Category, Address: r.Address,
			AmountKoinu: r.AmountKoinu, FeeKoinu: r.FeeKoinu, Vout: r.Vout, BlockHeight: r.BlockHeight,
		})
	}
}

func (w *Disk) scannedTxToDisk() []scannedTxJSON {
	if len(w.scannedTx) == 0 {
		return nil
	}
	out := make([]scannedTxJSON, len(w.scannedTx))
	for i, r := range w.scannedTx {
		out[i] = scannedTxJSON{
			TxID: r.TxID, Category: r.Category, Address: r.Address,
			AmountKoinu: r.AmountKoinu, FeeKoinu: r.FeeKoinu, Vout: r.Vout, BlockHeight: r.BlockHeight,
		}
	}
	return out
}

// ErrNoRawBlocks is returned when rescan cannot read block bodies.
var ErrNoRawBlocks = fmt.Errorf("no contiguous raw blocks for rescan")
