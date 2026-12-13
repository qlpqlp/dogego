// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"dogego/consensus"
	"dogego/store"
)

// SetBlockFilterIndex wires BIP158 basic filters so history scan can skip raw
// bodies that cannot contain a watched script. Missing filters still full-scan.
func (w *Disk) SetBlockFilterIndex(fx *store.BlockFilterIndex) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.filterIx = fx
	w.mu.Unlock()
}

func (w *Disk) blockFilterIndex() *store.BlockFilterIndex {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.filterIx
}

// filterCoversScanHeight is true when the basic-filter watermark already includes
// height. Core only consults the block filter index at heights it has indexed.
// A miss below that watermark still reads the body. Above it, Get would pebble-lookup
// and then stat a legacy filter file for every block, which made a full rescan
// pay a syscall per height while the index was still near genesis.
func filterCoversScanHeight(indexedThrough, height int64) bool {
	return indexedThrough >= 0 && height >= 0 && height <= indexedThrough
}

// filterSkipStoredBody is true when a stored basic filter misses every script.
// The filter is decoded once per block (Core GCSFilter::MatchAny). A header has
// no addresses; this is the SPV hit test (BIP158). False negatives are not
// allowed: any Get/match error reads the full block.
func filterSkipStoredBody(fx *store.BlockFilterIndex, hashLE [32]byte, scripts [][]byte) bool {
	if fx == nil || len(scripts) == 0 {
		return false
	}
	enc, _, err := fx.Get(hashLE)
	if err != nil || len(enc) == 0 {
		return false
	}
	ok, err := consensus.BasicFilterMayContainAny(hashLE, enc, scripts)
	if err != nil || ok {
		return false
	}
	return true
}
