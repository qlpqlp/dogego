// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
)

// trayIconImage returns the embedded official Dogecoin tray bitmap (32×32 PNG),
// or a simple generated fallback when the asset is missing.
func trayIconImage() *image.RGBA {
	if img, ok := decodeTrayPNG(trayIconPNG); ok {
		return img
	}
	return generateTrayImage()
}

func decodeTrayPNG(data []byte) (*image.RGBA, bool) {
	if len(data) < 8 {
		return nil, false
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	bounds := img.Bounds()
	out := image.NewRGBA(bounds)
	draw.Draw(out, bounds, img, bounds.Min, draw.Src)
	return out, true
}

func trayIconPNGBytes() []byte {
	if len(trayIconPNG) >= 8 {
		return trayIconPNG
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, generateTrayImage())
	return buf.Bytes()
}

func trayIconImageForNetwork(network string) *image.RGBA {
	if isTestnetNetwork(network) {
		if img, ok := decodeTrayPNG(trayIconTestnetPNG); ok {
			return img
		}
		return generateTestnetTrayImage()
	}
	return trayIconImage()
}

func trayIconBytesForNetwork(network string) []byte {
	return trayIconBytesFromImage(trayIconImageForNetwork(network))
}

// fitTrayIcon scales src into a square and keeps a clear margin so the tray
// cell does not clip the picture. Downscales average source pixels.
func fitTrayIcon(src *image.RGBA, size int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	if src == nil || size <= 0 {
		return dst
	}
	margin := 1
	if size >= 32 {
		margin = 2
	}
	if margin*2 >= size {
		margin = 0
	}
	inner := size - margin*2
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 || inner <= 0 {
		return dst
	}
	for y := 0; y < inner; y++ {
		y0 := sb.Min.Y + y*sh/inner
		y1 := sb.Min.Y + (y+1)*sh/inner
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < inner; x++ {
			x0 := sb.Min.X + x*sw/inner
			x1 := sb.Min.X + (x+1)*sw/inner
			if x1 <= x0 {
				x1 = x0 + 1
			}
			dst.SetRGBA(margin+x, margin+y, averageRGBA(src, x0, y0, x1, y1))
		}
	}
	return dst
}

func averageRGBA(src *image.RGBA, x0, y0, x1, y1 int) color.RGBA {
	if src == nil {
		return color.RGBA{}
	}
	var r, g, b, a, n uint32
	sb := src.Bounds()
	if x0 < sb.Min.X {
		x0 = sb.Min.X
	}
	if y0 < sb.Min.Y {
		y0 = sb.Min.Y
	}
	if x1 > sb.Max.X {
		x1 = sb.Max.X
	}
	if y1 > sb.Max.Y {
		y1 = sb.Max.Y
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := src.RGBAAt(x, y)
			r += uint32(c.R)
			g += uint32(c.G)
			b += uint32(c.B)
			a += uint32(c.A)
			n++
		}
	}
	if n == 0 {
		return color.RGBA{}
	}
	return color.RGBA{R: uint8(r / n), G: uint8(g / n), B: uint8(b / n), A: uint8(a / n)}
}

func isTestnetNetwork(network string) bool {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "testnet", "reboottestnet":
		return true
	default:
		return false
	}
}
