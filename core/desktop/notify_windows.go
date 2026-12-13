//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"fmt"
	"os/exec"
	"strings"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"

	"dogego/childproc"
)

func notifyIconIsICO() bool { return true }

func platformNotify(title, body string) {
	platformNotifyIcon(title, body, false)
}

func platformNotifyIcon(title, body string, playSound bool) {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	if title == "" && body == "" {
		return
	}
	iconLine := `$n.Icon = [System.Drawing.SystemIcons]::Information`
	if icon := notificationIconPath(); icon != "" {
		iconLine = `$n.Icon = New-Object System.Drawing.Icon ` + psQuote(icon)
	}
	script := fmt.Sprintf(
		`Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; $n=New-Object System.Windows.Forms.NotifyIcon; %s; $n.Visible=$true; $n.ShowBalloonTip(8000,%s,%s,[System.Windows.Forms.ToolTipIcon]::None); Start-Sleep -Seconds 9; $n.Dispose()`,
		iconLine, psQuote(title), psQuote(body),
	)
	// Each balloon is a ~9 s PowerShell process; a flood of small incoming txs
	// must not spawn an unbounded number of them.
	if notifyProcs.Add(1) > maxNotifyProcs {
		notifyProcs.Add(-1)
		return
	}
	cmd := childproc.HideWindow(exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script))
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		notifyProcs.Add(-1)
		return
	}
	go func() {
		_ = cmd.Wait()
		notifyProcs.Add(-1)
	}()
	if playSound {
		go playCoinSound()
	}
}

const maxNotifyProcs = 3

var notifyProcs atomic.Int32

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

var (
	winmm          = windows.NewLazySystemDLL("winmm.dll")
	mciSendStringW = winmm.NewProc("mciSendStringW")
)

func playCoinSound() {
	path := coinSoundPath()
	if path == "" {
		return
	}
	mci("close dogegoCoin")
	if mci("open \""+path+"\" type mpegvideo alias dogegoCoin") != 0 {
		if mci("open \""+path+"\" alias dogegoCoin") != 0 {
			return
		}
	}
	mci("play dogegoCoin")
}

func mci(cmd string) uintptr {
	p, err := windows.UTF16PtrFromString(cmd)
	if err != nil {
		return 1
	}
	r, _, _ := mciSendStringW.Call(uintptr(unsafe.Pointer(p)), 0, 0, 0)
	return r
}
