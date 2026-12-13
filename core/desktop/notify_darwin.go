//go:build darwin

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"fmt"
	"os/exec"
)

func notifyIconIsICO() bool { return false }

func platformNotify(title, body string) {
	platformNotifyIcon(title, body, false)
}

func platformNotifyIcon(title, body string, playSound bool) {
	if bin, err := exec.LookPath("terminal-notifier"); err == nil {
		args := []string{"-title", title, "-message", body, "-group", "dogego"}
		if icon := notificationIconPath(); icon != "" {
			args = append(args, "-appIcon", icon)
		}
		cmd := exec.Command(bin, args...)
		cmd.Stdout = nil
		cmd.Stderr = nil
		_ = cmd.Start()
	} else {
		script := fmt.Sprintf(`display notification %q with title %q`, body, title)
		cmd := exec.Command("osascript", "-e", script)
		cmd.Stdout = nil
		cmd.Stderr = nil
		_ = cmd.Start()
	}
	if playSound {
		go playCoinSound()
	}
}

func playCoinSound() {
	path := coinSoundPath()
	if path == "" {
		return
	}
	cmd := exec.Command("afplay", path)
	cmd.Stdout = nil
	cmd.Stderr = nil
	_ = cmd.Start()
}
