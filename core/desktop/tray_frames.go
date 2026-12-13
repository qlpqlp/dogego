// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"bytes"
	"image"
	"image/draw"
	"image/gif"
	"time"
)

const (
	// trayLogoHold is the opening DogeGo coin logo before the first status clip.
	trayLogoHold = 5 * time.Second
	// trayStatusHold is how long the current status clip plays (running, mining, or idle).
	trayStatusHold = 5 * time.Second
	// trayCoinHold is the coin logo on later turns of the rotation.
	trayCoinHold = 3 * time.Second
)

// trayRotationPhase is one turn of the system-tray icon.
// The coin logo opens for 5 seconds, the current status plays for 5 seconds,
// and after that the coin returns for 3 seconds between status clips.
func trayRotationPhase(step int) (kind string, hold time.Duration) {
	if step < 0 {
		step = 0
	}
	if step == 0 {
		return "logo", trayLogoHold
	}
	if step%2 == 1 {
		return "status", trayStatusHold
	}
	return "logo", trayCoinHold
}

// trayActivityMode picks the tray clip. Mining wins when the miner is running,
// even if peers are also connected.
func trayActivityMode(peers int, mining bool) string {
	if mining {
		return "mining"
	}
	if peers > 0 {
		return "running"
	}
	return "idle"
}

func decodeAnimatedFrames(data []byte) ([]*image.RGBA, []time.Duration) {
	if len(data) >= 6 {
		magic := string(data[:6])
		if magic == "GIF87a" || magic == "GIF89a" {
			return decodeGIFFrames(data)
		}
	}
	img, ok := decodeTrayPNG(data)
	if !ok || img == nil {
		return nil, nil
	}
	return []*image.RGBA{img}, []time.Duration{400 * time.Millisecond}
}

func decodeGIFFrames(data []byte) ([]*image.RGBA, []time.Duration) {
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil || g == nil || len(g.Image) == 0 {
		return nil, nil
	}
	w, h := g.Config.Width, g.Config.Height
	if w <= 0 || h <= 0 {
		b := g.Image[0].Bounds()
		w, h = b.Dx(), b.Dy()
	}
	if w <= 0 || h <= 0 {
		return nil, nil
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	backup := image.NewRGBA(canvas.Bounds())
	frames := make([]*image.RGBA, 0, len(g.Image))
	delays := make([]time.Duration, 0, len(g.Image))
	for i, src := range g.Image {
		draw.Draw(backup, backup.Bounds(), canvas, image.Point{}, draw.Src)
		if src != nil {
			draw.Draw(canvas, src.Bounds(), src, src.Bounds().Min, draw.Over)
		}
		frame := image.NewRGBA(canvas.Bounds())
		draw.Draw(frame, frame.Bounds(), canvas, image.Point{}, draw.Src)
		frames = append(frames, frame)
		cs := 10
		if i < len(g.Delay) && g.Delay[i] > 0 {
			cs = g.Delay[i]
		}
		d := time.Duration(cs) * 10 * time.Millisecond
		if d < 80*time.Millisecond {
			d = 80 * time.Millisecond
		}
		if d > time.Second {
			d = time.Second
		}
		delays = append(delays, d)
		disp := byte(0)
		if i < len(g.Disposal) {
			disp = g.Disposal[i]
		}
		switch disp {
		case gif.DisposalBackground:
			if src != nil {
				draw.Draw(canvas, src.Bounds(), image.Transparent, image.Point{}, draw.Src)
			}
		case gif.DisposalPrevious:
			draw.Draw(canvas, canvas.Bounds(), backup, image.Point{}, draw.Src)
		}
	}
	return frames, delays
}
