//go:build !windows && !linux && !darwin

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

func notifyIconIsICO() bool { return false }

func platformNotify(title, body string) {}

func platformNotifyIcon(title, body string, playSound bool) {}
