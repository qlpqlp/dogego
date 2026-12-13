// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"strings"
	"sync/atomic"
)

// walletNotifications is set when the system tray is running. Headless nodes stay quiet.
var walletNotifications atomic.Bool

func EnableWalletNotifications() {
	walletNotifications.Store(true)
}

func walletNotificationsOn() bool {
	return walletNotifications.Load()
}

// NotifyUpdateAvailable shows a native desktop notification when a newer release is found.
func NotifyUpdateAvailable(latestVersion, releaseURL string) {
	latestVersion = strings.TrimSpace(latestVersion)
	if latestVersion == "" {
		return
	}
	title := "DogeGo update available"
	body := "Version " + latestVersion + " is on GitHub Releases."
	if u := strings.TrimSpace(releaseURL); u != "" {
		body += " Open the dashboard or tray menu to install."
	}
	platformNotify(title, body)
}

// NotifyDiskSpaceLow shows a native desktop notification when the datadir volume is nearly full.
func NotifyDiskSpaceLow(message, advice string) {
	title := "DogeGo: low disk space"
	body := strings.TrimSpace(message)
	if body == "" {
		body = "The datadir drive is nearly full. Full block download is paused."
	}
	if a := strings.TrimSpace(advice); a != "" {
		body += " " + a
	}
	platformNotify(title, body)
}

// NotifyIncomingCoins shows a tray notification for doge paid to this wallet, and plays coin.mp3.
// amount is already formatted, for example "1.50 DOGE".
func NotifyIncomingCoins(amount string) {
	if !walletNotificationsOn() {
		return
	}
	amount = strings.TrimSpace(amount)
	if amount == "" {
		return
	}
	platformNotifyIcon("Incoming transaction", "You received "+amount, true)
}

// NotifyBlockFound shows a tray notification when this node mines a block that pays the wallet.
func NotifyBlockFound(amount string) {
	if !walletNotificationsOn() {
		return
	}
	body := "A block was found."
	if amount = strings.TrimSpace(amount); amount != "" {
		body = "A block was found. You received " + amount
	}
	platformNotifyIcon("Block found", body, true)
}
