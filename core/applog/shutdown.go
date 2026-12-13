// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package applog

import "sync"

var shutdownReason struct {
	mu     sync.Mutex
	logged bool
}

// NoteShutdown records why the node is stopping and writes it to debug.log once.
// The first caller wins: a console close that cancels via the stop func must not
// be relabelled by the stop func itself.
func NoteShutdown(reason string) {
	shutdownReason.mu.Lock()
	defer shutdownReason.mu.Unlock()
	if shutdownReason.logged || reason == "" {
		return
	}
	shutdownReason.logged = true
	Line("node", "shutdown requested: "+reason)
}
