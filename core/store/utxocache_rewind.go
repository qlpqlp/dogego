// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"
	"strconv"

	"dogego/pow"

	"github.com/cockroachdb/pebble"
)

// RewindProgressFn reports soft-rewind progress (applied height, target tip).
type RewindProgressFn func(applied, target int64)

// RewindTipAndReplay rolls chainActive tip back to keepThrough and re-applies stored
// bodies (keepThrough+1)..oldTip with possibleOverwrite. Used when ConnectBlock hits
// inputs-unavailable after an interrupted flush left tip metadata ahead of a consistent
// coin set. Does not wipe the Pebble chainstate (unlike Reset); only the tip cursor moves
// and the window is replayed from real on-disk bodies.
//
// Replay runs in bulk mode (deferred flushes) so a tens-of-thousands window finishes in
// minutes rather than thrashing the disk after every few blocks.
func (u *UtxoCache) RewindTipAndReplay(j *HeaderJournal, raw *RawBlockStore, keepThrough int64) error {
	return u.RewindTipAndReplayProgress(j, raw, keepThrough, nil)
}

// RewindTipAndReplayProgress is RewindTipAndReplay with an optional progress callback.
func (u *UtxoCache) RewindTipAndReplayProgress(j *HeaderJournal, raw *RawBlockStore, keepThrough int64, progress RewindProgressFn) error {
	if u == nil || j == nil || raw == nil {
		return fmt.Errorf("utxo rewind: missing stores")
	}
	oldTip := u.TipHeight()
	if oldTip < 0 {
		return nil
	}
	if keepThrough < -1 {
		return fmt.Errorf("utxo rewind: invalid keepThrough %d", keepThrough)
	}
	if keepThrough >= oldTip {
		return nil
	}
	u.BeginBulkReplay()
	defer func() { _ = u.EndBulkReplay() }()

	if keepThrough < 0 {
		u.Reset()
		return u.applyRangeProgress(j, raw, 0, oldTip, progress)
	}
	u.lock()
	u.tipHeight = keepThrough
	if u.db != nil {
		u.db.tip = keepThrough
		if err := u.db.db.Set(utxoMetaTip, []byte(strconv.FormatInt(keepThrough, 10)), pebble.Sync); err != nil {
			u.unlock()
			return fmt.Errorf("utxo rewind: tip meta: %w", err)
		}
		u.db.writeTipSidecar()
	}
	u.publishLocked()
	u.unlock()
	return u.applyRangeProgress(j, raw, keepThrough+1, oldTip, progress)
}

func (u *UtxoCache) applyRangeProgress(j *HeaderJournal, raw *RawBlockStore, fromHeight, toHeight int64, progress RewindProgressFn) error {
	for h := fromHeight; h <= toHeight; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			return err
		}
		id := pow.BlockHashLE(h80)
		if !raw.Has(id) {
			return fmt.Errorf("utxo rebuild: missing raw block at height %d", h)
		}
		payload, err := raw.Get(id)
		if err != nil {
			return err
		}
		if err := u.applyBlockRaw(payload, h, true); err != nil {
			return fmt.Errorf("height %d apply: %w", h, err)
		}
		if progress != nil && (h == toHeight || h%256 == 0) {
			progress(h, toHeight)
		}
	}
	return nil
}
