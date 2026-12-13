//go:build windows || linux || (darwin && cgo)

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"context"
	"fmt"
	"os"
	"time"

	"fyne.io/systray"

	"dogego/ui"
)

type trayClip struct {
	frames [][]byte
	delays []time.Duration
}

func prepareTrayClip(data []byte) trayClip {
	imgs, delays := decodeAnimatedFrames(data)
	clip := trayClip{}
	for i, img := range imgs {
		b := trayFrameIcon(img)
		if len(b) == 0 {
			continue
		}
		clip.frames = append(clip.frames, b)
		d := 400 * time.Millisecond
		if i < len(delays) {
			d = delays[i]
		}
		clip.delays = append(clip.delays, d)
	}
	return clip
}

// runTrayActivityIcons rotates the tray between the DogeGo coin logo and the
// current status clip. The logo stays up for 5 seconds, the status animation
// (running, mining, or idle) plays for 5 seconds, then the coin returns for
// 3 seconds, and the pair keeps alternating.
func runTrayActivityIcons(ctx context.Context, logo []byte) {
	if ctx == nil {
		ctx = context.Background()
	}
	idle := prepareTrayClip(ui.TrayIdlePNG())
	miningClip := prepareTrayClip(ui.TrayMiningGIF())
	running := prepareTrayClip(ui.TrayRunningGIF())
	step := 0
	for {
		if ctx.Err() != nil {
			return
		}
		kind, hold := trayRotationPhase(step)
		step++
		if kind == "logo" {
			safeSetTrayIcon(logo)
			if !sleepTray(ctx, hold) {
				return
			}
			continue
		}
		if !playTrayStatus(ctx, hold, logo, idle, miningClip, running) {
			return
		}
	}
}

// playTrayStatus loops the current activity clip until hold elapses.
// A still idle image is shown for the whole window. An animation keeps its
// own frame timing and is cut off when the window ends.
func playTrayStatus(ctx context.Context, hold time.Duration, logo []byte, idle, miningClip, running trayClip) bool {
	deadline := time.Now().Add(hold)
	mode := ""
	var clip trayClip
	frame := 0
	for {
		if ctx.Err() != nil {
			return false
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return true
		}
		peers, miningOn := ui.TrayActivity()
		next := trayActivityMode(peers, miningOn)
		nextClip := idle
		switch next {
		case "mining":
			nextClip = miningClip
		case "running":
			nextClip = running
		}
		if next != mode {
			mode = next
			clip = nextClip
			frame = 0
		}
		if len(clip.frames) == 0 {
			safeSetTrayIcon(logo)
			return sleepTray(ctx, remain)
		}
		if len(clip.frames) == 1 {
			safeSetTrayIcon(clip.frames[0])
			slice := 400 * time.Millisecond
			if slice > remain {
				slice = remain
			}
			if !sleepTray(ctx, slice) {
				return false
			}
			continue
		}
		safeSetTrayIcon(clip.frames[frame%len(clip.frames)])
		d := clip.delays[frame%len(clip.delays)]
		frame++
		if d > remain {
			d = remain
		}
		if !sleepTray(ctx, d) {
			return false
		}
	}
}

func safeSetTrayIcon(icon []byte) {
	if len(icon) == 0 {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "DogeGo systray: icon skipped: %v\n", r)
		}
	}()
	systray.SetIcon(icon)
}

func sleepTray(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		d = 100 * time.Millisecond
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
