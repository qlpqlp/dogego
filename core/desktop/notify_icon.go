// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"os"
	"path/filepath"
	"sync"

	"dogego/ui"
)

var notifyAssetsOnce sync.Once
var notifyIconPath string
var notifySoundPath string

func prepareNotifyAssets() {
	notifyAssetsOnce.Do(func() {
		dir := os.TempDir()
		iconName := "dogego-notify.png"
		if notifyIconIsICO() {
			iconName = "dogego-notify.ico"
		}
		iconPath := filepath.Join(dir, iconName)
		var icon []byte
		if notifyIconIsICO() {
			icon = trayIconBytesForNetwork("mainnet")
		} else if len(trayIconPNG) > 0 {
			icon = trayIconPNG
		}
		if len(icon) > 0 {
			if err := os.WriteFile(iconPath, icon, 0o644); err == nil {
				notifyIconPath = iconPath
			}
		}
		if sound := ui.CoinReceiveSound(); len(sound) > 0 {
			soundPath := filepath.Join(dir, "dogego-coin.mp3")
			if err := os.WriteFile(soundPath, sound, 0o644); err == nil {
				notifySoundPath = soundPath
			}
		}
	})
}

func notificationIconPath() string {
	prepareNotifyAssets()
	return notifyIconPath
}

func coinSoundPath() string {
	prepareNotifyAssets()
	return notifySoundPath
}
