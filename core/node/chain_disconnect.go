// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"fmt"

	"dogego/applog"
	"dogego/consensus"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// maxReorgDisconnectBlocks bounds how many tip blocks a reorg undoes in place.
// Deeper rewinds are recovery work (bad headers, corrupt store) and keep the full replay.
const maxReorgDisconnectBlocks = 288

var errStopTxWalk = errors.New("stop tx walk")

// loadTipBodiesForDisconnect reads the stored bodies for heights keepThrough+1..utxoTip
// before truncate prunes them. nil when the window is too deep or a body is missing.
func loadTipBodiesForDisconnect(j *store.HeaderJournal, raw *store.RawBlockStore, keepThrough, utxoTip int64) [][]byte {
	if j == nil || raw == nil || keepThrough < 0 || utxoTip <= keepThrough || utxoTip-keepThrough > maxReorgDisconnectBlocks {
		return nil
	}
	out := make([][]byte, 0, utxoTip-keepThrough)
	for h := keepThrough + 1; h <= utxoTip; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			return nil
		}
		payload, err := raw.Get(pow.BlockHashLE(h80))
		if err != nil || len(payload) == 0 {
			return nil
		}
		out = append(out, payload)
	}
	return out
}

// disconnectUtxoTip undoes the chainstate blocks above keepThrough (Core DisconnectTip)
// instead of replaying the whole chain from genesis. Spent coins come from the block
// undo kept at connect, else from the funding transactions via the tx index.
func (c *BlockStoreCtx) disconnectUtxoTip(blocks [][]byte, keepThrough int64) error {
	if c == nil || c.Utxo == nil || c.Raw == nil || c.Journal == nil {
		return fmt.Errorf("disconnect: missing stores")
	}
	// Spending a disconnected block's outputs is only exact when its txids are unique
	// (Core BIP30/BIP34): a coinbase that does not commit to its height can repeat an
	// earlier txid, and undoing it would also erase the earlier coin.
	for i, raw := range blocks {
		h := keepThrough + 1 + int64(i)
		var cb *wire.Tx
		err := wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
			cb = tx
			return errStopTxWalk
		})
		if err != nil && !errors.Is(err, errStopTxWalk) {
			return fmt.Errorf("disconnect: coinbase at %d: %w", h, err)
		}
		if cb == nil || len(cb.Vin) == 0 {
			return fmt.Errorf("disconnect: coinbase at %d has no input", h)
		}
		if got, ok := consensus.CoinbaseHeightFromScript(cb.Vin[0].Script); !ok || got != h {
			return fmt.Errorf("disconnect: coinbase at %d does not commit to its height (BIP34)", h)
		}
	}
	if restore, ok := c.Utxo.BlockUndoRestore(keepThrough+1, keepThrough+int64(len(blocks))); ok {
		err := c.Utxo.DisconnectTipBlocks(blocks, keepThrough, restore)
		if err == nil {
			return nil
		}
		applog.Line("utxo", fmt.Sprintf("disconnect: block undo incomplete (%v), trying tx index", err))
	}
	if c.TxIndex == nil {
		return fmt.Errorf("disconnect: no block undo and no tx index")
	}
	need, err := store.DisconnectSpentOutpoints(blocks)
	if err != nil {
		return err
	}
	type fund struct {
		op    store.DisconnectOutpoint
		value int64
		pk    []byte
		cb    bool
		block [32]byte
	}
	funds := make([]fund, 0, len(need))
	unknown := make(map[[32]byte]struct{})
	heights := make(map[[32]byte]int64)
	for _, op := range need {
		txid := pow.LEUint256DisplayHex(op.Hash[:])
		tx, err := store.LoadIndexedTx(c.TxIndex, c.Raw, txid)
		if err != nil || tx == nil {
			return fmt.Errorf("disconnect: funding tx %s: %v", txid, err)
		}
		if int(op.Index) >= len(tx.Vout) {
			return fmt.Errorf("disconnect: funding tx %s has no output %d", txid, op.Index)
		}
		blockHash, _, err := c.TxIndex.Lookup(txid)
		if err != nil {
			return fmt.Errorf("disconnect: funding block of %s: %w", txid, err)
		}
		if _, ok := heights[blockHash]; !ok {
			if h, herr := c.Journal.HeightByBlockHashLE(blockHash); herr == nil && h >= 0 {
				heights[blockHash] = h
			} else {
				unknown[blockHash] = struct{}{}
			}
		}
		o := tx.Vout[op.Index]
		funds = append(funds, fund{op: op, value: o.Value, pk: append([]byte(nil), o.PkScript...), cb: consensus.IsCoinbaseTx(tx), block: blockHash})
	}
	if len(unknown) > 0 {
		found, err := c.Journal.HeightsForHashes(unknown)
		if err != nil {
			return fmt.Errorf("disconnect: funding heights: %w", err)
		}
		for h, v := range found {
			heights[h] = v
		}
	}
	restore := make(map[[36]byte]store.UtxoEntry, len(funds))
	for _, f := range funds {
		h, ok := heights[f.block]
		if !ok || h < 0 || h > keepThrough {
			return fmt.Errorf("disconnect: funding block of %x:%d not on the kept chain", f.op.Hash, f.op.Index)
		}
		restore[store.UtxoOutpointKey(f.op.Hash, f.op.Index)] = store.UtxoEntry{Value: f.value, PkScript: f.pk, Height: h, Coinbase: f.cb}
	}
	return c.Utxo.DisconnectTipBlocks(blocks, keepThrough, restore)
}
