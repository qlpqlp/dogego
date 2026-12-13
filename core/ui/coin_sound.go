// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import _ "embed"

//go:embed static/coin.mp3
var coinReceiveMP3 []byte

// CoinReceiveSound is the clip played when doge arrives (desktop tray builds).
func CoinReceiveSound() []byte {
	return coinReceiveMP3
}
