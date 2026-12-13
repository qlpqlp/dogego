//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import "testing"

func TestTrayIconICOHeader(t *testing.T) {
	b := trayIconBytes()
	if len(b) < 62 {
		t.Fatalf("ico too short: %d", len(b))
	}
	if b[0] != 0 || b[1] != 0 || b[2] != 1 || b[3] != 0 {
		t.Fatalf("bad ico header % x", b[:4])
	}
	count := int(b[4]) | int(b[5])<<8
	if count != 4 {
		t.Fatalf("image count %d want 4 (16, 24, 32, 48)", count)
	}
	// First image directory entry starts at byte 6. Data offset is at +12.
	off := int(uint32(b[18]) | uint32(b[19])<<8 | uint32(b[20])<<16 | uint32(b[21])<<24)
	if off+40 > len(b) {
		t.Fatalf("image offset %d past end %d", off, len(b))
	}
	biSize := uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24
	if biSize != 40 {
		t.Fatalf("BITMAPINFOHEADER biSize %d want 40 (a longer header wraps the tray icon)", biSize)
	}
	// Every frame must use a 40-byte header. The 32px frame is inset so the
	// coin sits in the middle of the tray slot instead of touching the edges.
	base := 6
	for i := 0; i < count; i++ {
		ent := base + i*16
		dw := int(b[ent])
		if dw == 0 {
			dw = 256
		}
		foff := int(uint32(b[ent+12]) | uint32(b[ent+13])<<8 | uint32(b[ent+14])<<16 | uint32(b[ent+15])<<24)
		if foff+40 > len(b) {
			t.Fatalf("frame %d offset %d past end", i, foff)
		}
		got := uint32(b[foff]) | uint32(b[foff+1])<<8 | uint32(b[foff+2])<<16 | uint32(b[foff+3])<<24
		if got != 40 {
			t.Fatalf("frame %d biSize %d", i, got)
		}
		if dw != 32 {
			continue
		}
		// Top-left pixel is the last XOR row (bottom-up BGRA).
		stride := dw * 4
		top := foff + 40 + (dw-1)*stride
		if top+4 > len(b) {
			t.Fatalf("frame pixels past end")
		}
		if b[top+3] != 0 || b[top+stride-1] != 0 {
			t.Fatalf("32px icon has no transparent margin (left A=%d right A=%d)", b[top+3], b[top+stride-1])
		}
		opaque := false
		for y := 12; y < 20 && !opaque; y++ {
			row := foff + 40 + y*stride
			for x := 12; x < 20; x++ {
				if b[row+x*4+3] != 0 {
					opaque = true
					break
				}
			}
		}
		if !opaque {
			t.Fatalf("32px icon center is empty")
		}
	}
}
