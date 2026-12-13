// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

// Tray artwork in ui/static, played by the desktop system tray.
// dogego_idle.png while starting or disconnected, dogego_mining.gif while
// mining, dogego_running.gif while peers are connected.

func readStatic(name string) []byte {
	b, err := static.ReadFile("static/" + name)
	if err != nil || len(b) == 0 {
		return nil
	}
	return b
}

// TrayIdlePNG is the still picture used before peers are connected.
func TrayIdlePNG() []byte { return readStatic("dogego_idle.png") }

// TrayMiningGIF is the loop played while this node is mining.
func TrayMiningGIF() []byte { return readStatic("dogego_mining.gif") }

// TrayRunningGIF is the loop played while peers are connected.
func TrayRunningGIF() []byte { return readStatic("dogego_running.gif") }
