// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import "sync/atomic"

// Tray activity is published by the node and read by the system-tray animation.
var (
	trayPeers  atomic.Int32
	trayMining atomic.Bool
)

// SetTrayActivity records how many P2P sessions are up and whether solo mining is running.
func SetTrayActivity(peers int, mining bool) {
	if peers < 0 {
		peers = 0
	}
	trayPeers.Store(int32(peers))
	trayMining.Store(mining)
}

// TrayActivity returns the latest peer count and mining flag.
func TrayActivity() (peers int, mining bool) {
	return int(trayPeers.Load()), trayMining.Load()
}
