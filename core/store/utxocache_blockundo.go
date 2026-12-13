// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"

	"dogego/wire"
)

// BlockUndoKeep is how many recently connected blocks keep the coins they spent
// (Core rev*.dat). A reorg within this window disconnects without the tx index,
// which is still catching up on most nodes; without it a one-block reorg fell
// back to replaying the whole chain from genesis.
const BlockUndoKeep = 288

type utxoBlockUndo struct {
	height int64
	spent  map[[36]byte]UtxoEntry
	// created lists the outputs the block added, so a disconnect does not need
	// the block body. The header journal can already point at a competing block
	// at this height, and its body is not the one chainstate connected.
	created [][36]byte
}

// SetBlockUndoFloor records spent coins only for blocks at or above h. Deep
// initial connect never needs them and would pay a copy per input.
func (u *UtxoCache) SetBlockUndoFloor(h int64) {
	if u == nil {
		return
	}
	u.blockUndoFloor.Store(h)
}

func (u *UtxoCache) recordBlockUndo(height int64) bool {
	return height >= u.blockUndoFloor.Load()
}

// captureSpentLocked copies the coins tx is about to spend into spent. Caller holds u.mu.
func (u *UtxoCache) captureSpentLocked(tx *wire.Tx, spent map[[36]byte]UtxoEntry) {
	if isCoinbaseTx(tx) {
		return
	}
	for i := range tx.Vin {
		in := &tx.Vin[i]
		if isNullOutpoint(in) {
			continue
		}
		k := outpointKey(in.PrevHash, in.PrevIdx)
		if c, ok := u.coinLocked(k); ok {
			spent[k] = u.entryLocked(k, &c)
		}
	}
}

// appendCreatedKeys adds tx's output keys to created.
func appendCreatedKeys(tx *wire.Tx, created [][36]byte) [][36]byte {
	h := tx.TxHash()
	for oi := range tx.Vout {
		created = append(created, outpointKey(h, uint32(oi)))
	}
	return created
}

// overwritesUnspentLocked reports whether a coinbase reuses the txid of a coin
// that is still unspent (pre-BIP34 duplicate coinbase). Deleting its outputs on
// disconnect would also erase the older coin, so that block cannot be undone
// from the record alone. Only a coinbase can repeat a txid. Caller holds u.mu.
func (u *UtxoCache) overwritesUnspentLocked(tx *wire.Tx) bool {
	h := tx.TxHash()
	for oi := range tx.Vout {
		if _, ok := u.coinLocked(outpointKey(h, uint32(oi))); ok {
			return true
		}
	}
	return false
}

// storeBlockUndoLocked keeps spent and created for height and drops records it
// replaces or that fell out of the window. created == nil marks a block that
// DisconnectTipFromUndo must not undo. Caller holds u.mu.
func (u *UtxoCache) storeBlockUndoLocked(height int64, spent map[[36]byte]UtxoEntry, created [][36]byte) {
	kept := u.blockUndo[:0]
	for _, r := range u.blockUndo {
		if r.height < height && r.height > height-BlockUndoKeep {
			kept = append(kept, r)
		}
	}
	u.blockUndo = append(kept, utxoBlockUndo{height: height, spent: spent, created: created})
}

// DisconnectTipFromUndo undoes blocks keepThrough+1..tip from block undo alone
// (Core DisconnectBlock with rev*.dat), newest block first. It needs no block
// bodies, so a short rewind never has to replay the chain from genesis because
// the body chainstate connected is gone or the header at that height changed.
// Nothing changes when any height lacks a record. The result is flushed.
func (u *UtxoCache) DisconnectTipFromUndo(keepThrough int64) error {
	if u == nil {
		return fmt.Errorf("utxo undo disconnect: nil cache")
	}
	u.lock()
	defer u.unlock()
	tip := u.tipHeight
	if keepThrough < 0 || tip <= keepThrough {
		return fmt.Errorf("utxo undo disconnect: tip %d not above keep %d", tip, keepThrough)
	}
	byHeight := make(map[int64]*utxoBlockUndo, len(u.blockUndo))
	for i := range u.blockUndo {
		byHeight[u.blockUndo[i].height] = &u.blockUndo[i]
	}
	for h := keepThrough + 1; h <= tip; h++ {
		r, ok := byHeight[h]
		if !ok || r.created == nil {
			return fmt.Errorf("utxo undo disconnect: no undo record for height %d", h)
		}
	}
	for h := tip; h > keepThrough; h-- {
		r := byHeight[h]
		// Restore before deleting: a coin created and spent inside this block is
		// in both lists and must end up absent.
		for k, e := range r.spent {
			u.setCoinLocked(k, e, true)
		}
		for _, k := range r.created {
			u.deleteLocked(k)
		}
	}
	u.tipHeight = keepThrough
	u.dropBlockUndoAboveLocked(keepThrough)
	return u.flushLocked()
}

// BlockUndoRestore returns the coins spent by blocks from..through, or ok=false
// when any of those heights has no record.
func (u *UtxoCache) BlockUndoRestore(from, through int64) (map[[36]byte]UtxoEntry, bool) {
	if u == nil || from > through {
		return nil, false
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	byHeight := make(map[int64]map[[36]byte]UtxoEntry, len(u.blockUndo))
	for _, r := range u.blockUndo {
		byHeight[r.height] = r.spent
	}
	out := make(map[[36]byte]UtxoEntry)
	for h := from; h <= through; h++ {
		spent, ok := byHeight[h]
		if !ok {
			return nil, false
		}
		for k, e := range spent {
			out[k] = e
		}
	}
	return out, true
}

// dropBlockUndoAboveLocked forgets records for heights above keep. Caller holds u.mu.
func (u *UtxoCache) dropBlockUndoAboveLocked(keep int64) {
	kept := u.blockUndo[:0]
	for _, r := range u.blockUndo {
		if r.height <= keep {
			kept = append(kept, r)
		}
	}
	u.blockUndo = kept
}
