// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// BootStatus is a live startup load snapshot for the dashboard overlay.
type BootStatus struct {
	Stage      string `json:"stage"`
	File       string `json:"file,omitempty"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total"`
	ItemsDone  uint64 `json:"items_done"`
	ItemsTotal uint64 `json:"items_total"`
	Ready      bool   `json:"ready"`
	Detail     string `json:"detail,omitempty"`
}

var (
	bootMu     sync.Mutex
	bootCur    BootStatus
	bootReady  atomic.Bool
	// chainstateRecoverOwnsDisk is set while soft rewind / bulk replay runs so
	// wallet history and other secondary work yield disk I/O (Core-like priority).
	chainstateRecoverOwnsDisk atomic.Bool
)

// SetChainstateRecoverOwnsDisk marks soft-rewind / bulk chainstate recovery in flight.
func SetChainstateRecoverOwnsDisk(v bool) {
	chainstateRecoverOwnsDisk.Store(v)
}

// ChainstateRecoverOwnsDisk is true while soft rewind is replaying stored bodies.
func ChainstateRecoverOwnsDisk() bool {
	return chainstateRecoverOwnsDisk.Load()
}

// SetBootStatus replaces the visible startup stage (file loads, peer wait).
// Ready=false with a recovering/flushing detail clears the ready latch so the
// WebUI bottom dock can show "Recovering…" even after an earlier MarkBootReady.
func SetBootStatus(s BootStatus) {
	bootMu.Lock()
	bootCur = s
	bootMu.Unlock()
	if s.Ready {
		bootReady.Store(true)
		return
	}
	d := strings.ToLower(s.Detail)
	if strings.Contains(d, "recovering") ||
		strings.Contains(d, "interrupted") ||
		strings.Contains(d, "flushing chainstate") ||
		strings.Contains(d, "verifying chainstate") {
		bootReady.Store(false)
	}
}

// MarkBootReady hides the loading overlay once stores and the first peer path are armed.
func MarkBootReady() {
	bootMu.Lock()
	bootCur.Ready = true
	bootCur.Stage = "ready"
	bootCur.Detail = "Node is ready"
	bootMu.Unlock()
	bootReady.Store(true)
}

// BootStatusSnapshot returns the current startup overlay fields.
func BootStatusSnapshot() BootStatus {
	bootMu.Lock()
	s := bootCur
	bootMu.Unlock()
	d := strings.ToLower(s.Detail)
	// Soft rewind / flush must stay Ready=false even if MarkBootReady latched earlier;
	// otherwise the dock shows a multi-day connect ETA over "Recovering…".
	if strings.Contains(d, "recovering") ||
		strings.Contains(d, "flushing chainstate") ||
		strings.Contains(d, "interrupted") {
		s.Ready = false
		return s
	}
	s.Ready = bootReady.Load() || s.Ready
	return s
}

// BootIsReady is true after MarkBootReady (or SetBootStatus with Ready).
func BootIsReady() bool {
	return bootReady.Load()
}

// publishChainstateFlushProgress surfaces a multi-batch UTXO flush on the WebUI
// bottom dock (Ready=false + Flushing detail). Callers must MarkBootReady when done.
func publishChainstateFlushProgress(written, dirty int) {
	if dirty <= 0 {
		dirty = 1
	}
	if written < 0 {
		written = 0
	}
	SetBootStatus(BootStatus{
		Stage:      "utxo",
		File:       UtxoChainstateDirName,
		Ready:      false,
		Detail:     "Flushing chainstate · " + strconv.Itoa(written) + " / " + strconv.Itoa(dirty) + " coins",
		ItemsDone:  uint64(written),
		ItemsTotal: uint64(dirty),
	})
}
