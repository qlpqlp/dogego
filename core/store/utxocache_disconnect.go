// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"

	"dogego/wire"
)

// DisconnectOutpoint is a prevout spent by a block being disconnected.
type DisconnectOutpoint struct {
	Hash  [32]byte
	Index uint32
}

// DisconnectSpentOutpoints lists the prevouts spent by blocks that are not created
// inside the same blocks. Those are the coins DisconnectTipBlocks must restore.
func DisconnectSpentOutpoints(blocks [][]byte) ([]DisconnectOutpoint, error) {
	created := make(map[[32]byte]struct{})
	for _, raw := range blocks {
		if err := wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
			created[tx.TxHash()] = struct{}{}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	seen := make(map[[36]byte]struct{})
	var out []DisconnectOutpoint
	for _, raw := range blocks {
		if err := wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
			if isCoinbaseTx(tx) {
				return nil
			}
			for i := range tx.Vin {
				in := &tx.Vin[i]
				if isNullOutpoint(in) {
					continue
				}
				if _, ok := created[in.PrevHash]; ok {
					continue
				}
				k := outpointKey(in.PrevHash, in.PrevIdx)
				if _, ok := seen[k]; ok {
					continue
				}
				seen[k] = struct{}{}
				out = append(out, DisconnectOutpoint{Hash: in.PrevHash, Index: in.PrevIdx})
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DisconnectTipBlocks undoes blocks keepThrough+1..tip (Core DisconnectBlock).
// blocks[i] is the stored body at height keepThrough+1+i. Every output those blocks
// created is spent, and every prevout they spent is restored from restore, which the
// caller fills from validated stored bodies (tx index). Nothing changes when a coin
// is missing from restore, so the caller can fall back to a full replay.
// The result is flushed so the durable tip matches the new chainActive.
func (u *UtxoCache) DisconnectTipBlocks(blocks [][]byte, keepThrough int64, restore map[[36]byte]UtxoEntry) error {
	if u == nil {
		return fmt.Errorf("utxo disconnect: nil cache")
	}
	tip := u.TipHeight()
	if keepThrough < 0 || tip <= keepThrough {
		return fmt.Errorf("utxo disconnect: tip %d not above keep %d", tip, keepThrough)
	}
	if int64(len(blocks)) != tip-keepThrough {
		return fmt.Errorf("utxo disconnect: have %d bodies for heights %d..%d", len(blocks), keepThrough+1, tip)
	}
	need, err := DisconnectSpentOutpoints(blocks)
	if err != nil {
		return fmt.Errorf("utxo disconnect: parse: %w", err)
	}
	for _, op := range need {
		if _, ok := restore[outpointKey(op.Hash, op.Index)]; !ok {
			return fmt.Errorf("utxo disconnect: no funding coin for %x:%d", op.Hash, op.Index)
		}
	}
	u.lock()
	if u.tipHeight != tip {
		u.unlock()
		return fmt.Errorf("utxo disconnect: tip moved %d -> %d", tip, u.tipHeight)
	}
	// Spend created outputs first so a restored prevout is never deleted again.
	for i := len(blocks) - 1; i >= 0; i-- {
		if err := wire.ForEachBlockTx(blocks[i], func(_ uint32, tx *wire.Tx) error {
			h := tx.TxHash()
			for oi := range tx.Vout {
				u.deleteLocked(outpointKey(h, uint32(oi)))
			}
			return nil
		}); err != nil {
			u.unlock()
			return fmt.Errorf("utxo disconnect: parse: %w", err)
		}
	}
	for _, op := range need {
		k := outpointKey(op.Hash, op.Index)
		u.setCoinLocked(k, restore[k], true)
	}
	u.tipHeight = keepThrough
	u.dropBlockUndoAboveLocked(keepThrough)
	err = u.flushLocked()
	u.unlock()
	return err
}
