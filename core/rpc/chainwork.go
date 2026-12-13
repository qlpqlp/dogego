// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/binary"
	"fmt"
	"math/big"

	"dogego/pow"
	"dogego/store"
)

// CumulativeChainWorkBig returns total chain work for heights 0..through (inclusive). through < 0 yields 0.
func CumulativeChainWorkBig(j HeaderJournal, through int64) (*big.Int, error) {
	return cumulativeChainworkBig(j, through)
}

// cumulativeChainworkBig returns total chain work for heights 0..through (inclusive). through < 0 yields 0.
func cumulativeChainworkBig(j HeaderJournal, through int64) (*big.Int, error) {
	sum := new(big.Int)
	if through < 0 {
		return sum, nil
	}
	if sj, ok := j.(*store.HeaderJournal); ok {
		// Stream: ReadHeadersThrough allocated (through+1)*80 bytes at once.
		err := sj.ForEachHeader(0, through, func(_ int64, h80 []byte) error {
			w, err := pow.BlockProofFromBits(binary.LittleEndian.Uint32(h80[72:76]))
			if err != nil {
				return err
			}
			sum.Add(sum, w)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return sum, nil
	}
	for h := int64(0); h <= through; h++ {
		buf, err := j.ReadHeaderAt(h)
		if err != nil {
			return nil, err
		}
		bits := binary.LittleEndian.Uint32(buf[72:76])
		w, err := pow.BlockProofFromBits(bits)
		if err != nil {
			return nil, err
		}
		sum.Add(sum, w)
	}
	return sum, nil
}

// chainworkHexAt is the per-block form (getblock / getblockheader). The block
// exists, so its work is a fact: ask the node cache directly even while it is
// still warming (Core reads CBlockIndex::nChainWork) instead of printing "0".
func chainworkHexAt(j HeaderJournal, height int64, paths *DataPaths) string {
	if height < 0 {
		return "0"
	}
	if paths != nil && paths.CumulativeChainWork != nil {
		if w, ok := paths.CumulativeChainWork(height); ok {
			return pow.ChainworkHex(w)
		}
	}
	if w, ok := chainWorkThrough(j, height, paths); ok {
		return pow.ChainworkHex(w)
	}
	return "0"
}

// cumulativeChainworkHex returns total chain work through height through (inclusive), as lowercase hex.
func cumulativeChainworkHex(j HeaderJournal, through int64) (string, error) {
	if through < 0 {
		return "0", fmt.Errorf("negative through height %d", through)
	}
	sum, err := cumulativeChainworkBig(j, through)
	if err != nil {
		return "", err
	}
	return pow.ChainworkHex(sum), nil
}
