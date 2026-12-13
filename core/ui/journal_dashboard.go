// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/binary"
	"time"

	"dogego/store"
)

// journalTipForDashboard returns header tip/count for /api/summary without blocking on header sync locks.
func journalTipForDashboard(j *store.HeaderJournal) (tip, count int64, err error) {
	if j == nil {
		return -1, 0, nil
	}
	if j.HeaderLayout() == "segments" {
		// headers/manifest.json is flushed lazily; the in-memory tip is the truth
		// for "did we get the last block". Take whichever is newer so the Overview
		// never shows the tip stepping back while peers already list the new height.
		live, _, liveOK := j.TipSnapshotNoWait()
		if m, ok := store.ReadSegmentManifest(j.ChainDir()); ok {
			tip = m.TipHeight
			if liveOK && live > tip {
				tip = live
			}
			return tip, tip + 1, nil
		}
		if liveOK {
			return live, live + 1, nil
		}
	}
	tip, count, err = j.SyncTipFromDisk()
	if err != nil {
		return tip, count, err
	}
	if mtip, ok := store.ReadSegmentManifestTip(j.ChainDir()); ok && mtip > tip {
		tip = mtip
		count = mtip + 1
	}
	return tip, count, nil
}

// journalBestHashForDashboard returns tip block hash without waiting on in-memory journal locks.
func journalBestHashForDashboard(j *store.HeaderJournal) (string, error) {
	if j == nil {
		return "", nil
	}
	if j.HeaderLayout() == "segments" {
		live, liveHash, liveOK := j.TipSnapshotNoWait()
		if m, ok := store.ReadSegmentManifest(j.ChainDir()); ok && m.TipHashHex != "" {
			// Keep hash and height from the same source: when the in-memory tip is
			// ahead of the lazily flushed manifest, report the in-memory hash.
			if liveOK && live > m.TipHeight && liveHash != "" {
				return liveHash, nil
			}
			return m.TipHashHex, nil
		}
		if liveOK && liveHash != "" {
			return liveHash, nil
		}
	}
	return j.BestBlockHashHex()
}

// journalHeaderTipTimeUnix is the header tip nTime. A heavy summary can keep an
// older dogego_header_tip_time for hours after the tip has moved.
func journalHeaderTipTimeUnix(j *store.HeaderJournal, tip int64) int64 {
	if j == nil || tip < 0 {
		return 0
	}
	h80, err := j.ReadHeaderAt(tip)
	if err != nil || len(h80) < 72 {
		return 0
	}
	return int64(binary.LittleEndian.Uint32(h80[68:72]))
}

// journalHeaderTipAgeSec is wall-clock age of the header tip nTime (not peer-adjusted).
func journalHeaderTipAgeSec(j *store.HeaderJournal, tip int64) int64 {
	nTime := journalHeaderTipTimeUnix(j, tip)
	if nTime <= 0 {
		return 0
	}
	now := time.Now().Unix()
	if now <= nTime {
		return 0
	}
	return now - nTime
}
