// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"os"
	"path/filepath"

	"dogego/chain"
	"dogego/pow"
	"dogego/wire"
)

// TxIndexSparseThrough samples heights in [0, through] and reports whether any indexed tx or
// non-coinbase parent lookup is missing from the tx index (entry count can still match rawblocks).
// Heights above the catch-up watermark (IndexedThrough) are not sampled: the background
// worker has not claimed them yet, so their absence is expected rather than sparse.
func TxIndexSparseThrough(j *HeaderJournal, raw *RawBlockStore, txIx *TxIndex, net chain.Network, through, step int64) (sparse bool, err error) {
	if j == nil || raw == nil || txIx == nil || through < 0 {
		return false, nil
	}
	if wm := txIx.IndexedThrough(); wm >= 0 && wm < through {
		through = wm
	}
	if through < 0 {
		return false, nil
	}
	if step < 1 {
		step = 1
	}
	for h := int64(0); h <= through; h += step {
		if !HasStoredBodyAtHeight(j, raw, h, net) {
			continue
		}
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			return false, err
		}
		block, err := raw.Get(pow.BlockHashLE(h80))
		if err != nil {
			continue
		}
		var miss bool
		err = wire.ForEachBlockTx(block, func(i uint32, tx *wire.Tx) error {
			if !txIx.confirmedFileExists(tx.TxHash()) {
				miss = true
				return sparseStop{}
			}
			if i == 0 {
				return nil
			}
			for j := range tx.Vin {
				in := &tx.Vin[j]
				if isNullOutpoint(in) {
					continue
				}
				if !txIx.confirmedFileExists(in.PrevHash) {
					miss = true
					return sparseStop{}
				}
			}
			return nil
		})
		if miss {
			return true, nil
		}
		if err != nil && !isSparseStop(err) {
			return false, err
		}
	}
	return false, nil
}

type sparseStop struct{}

func (sparseStop) Error() string { return "sparse" }

func isSparseStop(err error) bool {
	_, ok := err.(sparseStop)
	return ok
}

// confirmedFileExists reports whether the txid is indexed (database entry or legacy file).
func (x *TxIndex) confirmedFileExists(prevHash [32]byte) bool {
	if x == nil {
		return false
	}
	if x.hasTx(prevHash) {
		return true
	}
	_, err := os.Stat(filepath.Join(x.root, txidRPCFileName(prevHash)))
	return err == nil
}

// RepairTxIndexIfSparse rebuilds the tx index when sampled parent lookups are missing.
func RepairTxIndexIfSparse(chainDir string, j *HeaderJournal, raw *RawBlockStore, txIx *TxIndex, net chain.Network, through, step int64, minRawBlocks int) (ReindexTxReport, bool, error) {
	var empty ReindexTxReport
	if chainDir == "" || j == nil || raw == nil || txIx == nil || through < 0 {
		return empty, false, nil
	}
	rawN, err := raw.Count()
	if err != nil {
		return empty, false, err
	}
	if rawN < minRawBlocks {
		return empty, false, nil
	}
	// Catch-up from an empty database (or a restart before the first watermark
	// flush) is the background worker's job. Sampling 0..tip here sees every
	// height as missing and would ReindexTxFromRawBlocks of the whole chain.
	if txIx.IndexedThrough() < 0 {
		return empty, false, nil
	}
	sparse, err := TxIndexSparseThrough(j, raw, txIx, net, through, step)
	if err != nil {
		return empty, false, err
	}
	if !sparse {
		return empty, false, nil
	}
	rep, err := ReindexTxFromRawBlocksWithStore(chainDir, false, txIx, nil, raw)
	if err != nil {
		return empty, false, err
	}
	return rep, true, nil
}
