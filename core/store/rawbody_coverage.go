// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import "dogego/pow"

// rawContigMemo is the last height ContiguousRawBodyHeight proved, with its hash.
type rawContigMemo struct {
	gen    uint64
	height int64
	hash   [32]byte
}

// ContiguousRawBodyHeight returns the highest height h such that block bodies exist for every
// header in [0, h] under native rawblocks/, or -1 when genesis is missing.
//
// The walk resumes after the last proved height while no body was removed and that
// height still carries the same block hash (a reorg or header rewind below it
// changes the hash). Wallet rescans, filter repair and RPC call this often, and a
// walk from genesis touched every one of 6M+ mainnet headers each time.
func ContiguousRawBodyHeight(j *HeaderJournal, raw *RawBlockStore) (int64, error) {
	if j == nil || raw == nil {
		return -1, nil
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return -1, err
	}
	gen := raw.removeGen.Load()
	start := int64(0)
	var lastHash [32]byte
	if m := raw.contigMemo.Load(); m != nil && m.gen == gen && m.height <= tip {
		if h80, err := j.ReadHeaderAt(m.height); err == nil && pow.BlockHashLE(h80) == m.hash && raw.Has(m.hash) {
			start = m.height + 1
			lastHash = m.hash
		}
	}
	last := start - 1
	for h := start; h <= tip; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			return -1, err
		}
		id := pow.BlockHashLE(h80)
		if !raw.Has(id) {
			break
		}
		last = h
		lastHash = id
	}
	if last >= start {
		raw.contigMemo.Store(&rawContigMemo{gen: gen, height: last, hash: lastHash})
	}
	return last, nil
}
