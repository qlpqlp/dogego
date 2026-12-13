// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import "runtime"

// pebbleBytesPerSync is the incremental sstable sync interval for Pebble.
//
// On Windows Pebble has no sync_file_range, so every 512 KiB step of a compaction
// became a full FlushFileBuffers. Live profile during deep connect: 33s of 60s in
// fsync, starving chainstate reads. Each sstable is still synced once when it is
// finished, before the manifest references it, so durability is unchanged.
// Zero keeps Pebble's default elsewhere.
func pebbleBytesPerSync() int {
	if runtime.GOOS == "windows" {
		return 1 << 30
	}
	return 0
}
