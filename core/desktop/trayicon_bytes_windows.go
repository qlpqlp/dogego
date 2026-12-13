//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"bytes"
	"encoding/binary"
	"image"
)

// fyne.io/systray on Windows uses LoadImage(IMAGE_ICON), which requires ICO bytes (not PNG).
func trayIconBytes() []byte {
	return trayIconBytesFromImage(trayIconImage())
}

func trayIconBytesFromImage(img *image.RGBA) []byte {
	if img == nil {
		return encodeICO(trayIconImage())
	}
	// The tray coin is letterboxed into the sizes Windows actually asks for.
	// Menu glyphs are already drawn at their slot size and must stay pixel-exact.
	b := img.Bounds()
	if b.Dx() == 32 && b.Dy() == 32 {
		return encodeICO(img)
	}
	return encodeICOFrames([]*image.RGBA{img})
}

// encodeICO writes a multi-size icon. LoadImage asks for the large system icon
// (SM_CXICON). A single hand-built 32x32 image whose bitmap header was longer
// than biSize shifted every row, so the right edge of the coin wrapped onto the
// left of the tray slot.
func encodeICO(img *image.RGBA) []byte {
	if img == nil {
		return nil
	}
	sizes := []int{16, 24, 32, 48}
	frames := make([]*image.RGBA, 0, len(sizes))
	for _, sz := range sizes {
		frames = append(frames, fitTrayIcon(img, sz))
	}
	return encodeICOFrames(frames)
}

func encodeICOFrames(frames []*image.RGBA) []byte {
	type frame struct {
		img  *image.RGBA
		data []byte
	}
	var built []frame
	for _, img := range frames {
		if img == nil {
			continue
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		if w <= 0 || h <= 0 || w > 256 || h > 256 {
			continue
		}
		built = append(built, frame{img: img, data: encodeICOImage(img)})
	}
	if len(built) == 0 {
		return nil
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(built)))
	offset := uint32(6 + 16*len(built))
	for _, fr := range built {
		w, h := fr.img.Bounds().Dx(), fr.img.Bounds().Dy()
		wb, hb := byte(w), byte(h)
		if w == 256 {
			wb = 0
		}
		if h == 256 {
			hb = 0
		}
		buf.WriteByte(wb)
		buf.WriteByte(hb)
		buf.WriteByte(0)
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fr.data)))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(fr.data))
	}
	for _, fr := range built {
		_, _ = buf.Write(fr.data)
	}
	return buf.Bytes()
}

// encodeICOImage is one ICO image: a 40-byte BITMAPINFOHEADER, bottom-up BGRA
// pixels, then the 1-bit AND mask. biSize must match the bytes actually written
// or Windows treats the extra header bytes as pixels and the icon wraps.
func encodeICOImage(img *image.RGBA) []byte {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	pixelSize := w * h * 4
	andRow := ((w + 31) / 32) * 4
	andSize := andRow * h

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(pixelSize))
	for i := 0; i < 4; i++ {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	}
	if buf.Len() != 40 {
		return nil
	}
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.RGBAAt(x+bounds.Min.X, y+bounds.Min.Y)
			buf.WriteByte(c.B)
			buf.WriteByte(c.G)
			buf.WriteByte(c.R)
			buf.WriteByte(c.A)
		}
	}
	mask := make([]byte, andSize)
	for y := 0; y < h; y++ {
		srcY := bounds.Min.Y + (h - 1 - y)
		row := mask[y*andRow : (y+1)*andRow]
		for x := 0; x < w; x++ {
			c := img.RGBAAt(bounds.Min.X+x, srcY)
			if c.A < 128 {
				row[x/8] |= 1 << (7 - uint(x%8))
			}
		}
	}
	_, _ = buf.Write(mask)
	return buf.Bytes()
}
