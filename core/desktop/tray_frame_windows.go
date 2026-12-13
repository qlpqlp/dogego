//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import "image"

func trayFrameIcon(img *image.RGBA) []byte {
	if img == nil {
		return nil
	}
	return encodeICO(img)
}
