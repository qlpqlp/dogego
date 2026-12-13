// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"errors"
	"fmt"

	"dogego/analytics"
)

// ErrChainstateDiskFull means a chainstate flush was refused before touching
// Pebble because the volume cannot hold it. Pebble panics when it cannot create
// its next WAL file, so a flush must not start on a full disk (live: Windows
// grew hiberfil.sys during hibernate, the shutdown flush failed, and Close
// retried the same 2.1M-coin flush into a Pebble panic). Dirty coins stay in
// memory; the last durable tip is unchanged and blocks after it replay on start.
var ErrChainstateDiskFull = errors.New("chainstate flush: not enough free disk space")

// chainstateFlushMarginBytes covers the undo file, Pebble memtable flush and the
// first compaction that follow a commit.
const chainstateFlushMarginBytes = 512 << 20

// volumeFreeBytes is replaceable in tests.
var volumeFreeBytes = func(dir string) (uint64, error) {
	free, _, err := analytics.VolumeUsage(dir)
	return free, err
}

// chainstateFlushSpaceCheck estimates WAL + SST + undo for dirty coins and
// refuses the flush when the volume is short. An unavailable probe never blocks.
func chainstateFlushSpaceCheck(dir string, dirty int) error {
	if dir == "" {
		return nil
	}
	free, err := volumeFreeBytes(dir)
	if err != nil {
		return nil
	}
	need := uint64(dirty)*110*3 + chainstateFlushMarginBytes
	if free < need {
		return fmt.Errorf("%w: %d MiB free, about %d MiB needed for %d dirty coins", ErrChainstateDiskFull, free>>20, need>>20, dirty)
	}
	return nil
}
