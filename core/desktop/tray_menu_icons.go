// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"bytes"
	"embed"
	"image"
	"image/color"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

// Google Material Icons Round (Apache 2.0), matching the web dashboard names.
//
//go:embed materialicons/*.svg
var materialIconSVGs embed.FS

type trayMenuGlyph int

const (
	trayGlyphDashboard trayMenuGlyph = iota
	trayGlyphConsole
	trayGlyphSend
	trayGlyphReceive
	trayGlyphPeer
	trayGlyphUpdates
	trayGlyphDownload
	trayGlyphInstall
	trayGlyphGitHub
	trayGlyphDismiss
	trayGlyphQuit
)

const trayMenuIconSize = 24

func trayMenuIconBytes(kind trayMenuGlyph) []byte {
	return trayIconBytesFromImage(renderTrayMenuIcon(kind))
}

func trayMaterialIconFile(kind trayMenuGlyph) string {
	switch kind {
	case trayGlyphDashboard:
		return "home.svg"
	case trayGlyphConsole:
		return "terminal.svg"
	case trayGlyphSend:
		return "send.svg"
	case trayGlyphReceive:
		return "call_received.svg"
	case trayGlyphPeer:
		return "lan.svg"
	case trayGlyphUpdates:
		return "system_update_alt.svg"
	case trayGlyphDownload:
		return "download.svg"
	case trayGlyphInstall:
		return "install_desktop.svg"
	case trayGlyphGitHub:
		return "open_in_new.svg"
	case trayGlyphDismiss:
		return "close.svg"
	case trayGlyphQuit:
		return "power_settings_new.svg"
	default:
		return "home.svg"
	}
}

func renderTrayMenuIcon(kind trayMenuGlyph) *image.RGBA {
	svg, err := materialIconSVGs.ReadFile("materialicons/" + trayMaterialIconFile(kind))
	if err != nil {
		return image.NewRGBA(image.Rect(0, 0, trayMenuIconSize, trayMenuIconSize))
	}
	icon, err := oksvg.ReadIconStream(bytes.NewReader(svg))
	if err != nil {
		return image.NewRGBA(image.Rect(0, 0, trayMenuIconSize, trayMenuIconSize))
	}
	if icon.ViewBox.W == 0 || icon.ViewBox.H == 0 {
		icon.ViewBox.W = 24
		icon.ViewBox.H = 24
	}
	icon.SetTarget(0, 0, float64(trayMenuIconSize), float64(trayMenuIconSize))
	img := image.NewRGBA(image.Rect(0, 0, trayMenuIconSize, trayMenuIconSize))
	scanner := rasterx.NewScannerGV(trayMenuIconSize, trayMenuIconSize, img, img.Bounds())
	icon.Draw(rasterx.NewDasher(trayMenuIconSize, trayMenuIconSize, scanner), 1)
	tintTrayMenuIcon(img, color.RGBA{0x3C, 0x40, 0x43, 0xFF})
	return img
}

func tintTrayMenuIcon(img *image.RGBA, c color.RGBA) {
	if img == nil {
		return
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			p := img.RGBAAt(x, y)
			if p.A == 0 {
				continue
			}
			img.SetRGBA(x, y, color.RGBA{R: c.R, G: c.G, B: c.B, A: p.A})
		}
	}
}
