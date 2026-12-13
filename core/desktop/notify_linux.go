//go:build linux

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"os/exec"
)

func notifyIconIsICO() bool { return false }

func platformNotify(title, body string) {
	platformNotifyIcon(title, body, false)
}

func platformNotifyIcon(title, body string, playSound bool) {
	args := []string{"--app-name=DogeGo"}
	if icon := notificationIconPath(); icon != "" {
		args = append(args, "--icon="+icon)
	}
	args = append(args, title, body)
	cmd := exec.Command("notify-send", args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	_ = cmd.Start()
	if playSound {
		go playCoinSound()
	}
}

func playCoinSound() {
	path := coinSoundPath()
	if path == "" {
		return
	}
	candidates := [][]string{
		{"mpg123", "-q", path},
		{"ffplay", "-nodisp", "-autoexit", "-loglevel", "error", path},
		{"mpv", "--no-video", "--really-quiet", path},
		{"gst-play-1.0", "--quiet", path},
		{"cvlc", "--play-and-exit", "--intf", "dummy", path},
	}
	for _, args := range candidates {
		bin, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(bin, args[1:]...)
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err == nil {
			return
		}
	}
}
