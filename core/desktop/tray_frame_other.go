//go:build !windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"bytes"
	"image"
	"image/png"
)

func trayFrameIcon(img *image.RGBA) []byte {
	if img == nil {
		return nil
	}
	fitted := fitTrayIcon(img, 32)
	var buf bytes.Buffer
	if err := png.Encode(&buf, fitted); err != nil {
		return nil
	}
	return buf.Bytes()
}
