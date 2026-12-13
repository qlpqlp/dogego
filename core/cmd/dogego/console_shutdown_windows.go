//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"

	"dogego/applog"
	"dogego/node"
)

const (
	ctrlCEvent       = 0
	ctrlBreakEvent   = 1
	ctrlCloseEvent   = 2
	ctrlLogoffEvent  = 5
	ctrlShutdownEvent = 6
)

var consoleShutdownOnce atomic.Uint32

// installConsoleGracefulShutdown maps closing the console window (X) and Ctrl+Break
// to the same cancel used for Ctrl+C, so defers in node.Run can flush chain data.
func installConsoleGracefulShutdown(cancel context.CancelFunc) {
	if cancel == nil {
		return
	}
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setConsoleCtrlHandler := kernel32.NewProc("SetConsoleCtrlHandler")
	cb := syscall.NewCallback(func(ctrlType uint32) uintptr {
		switch ctrlType {
		case ctrlCEvent, ctrlBreakEvent:
			if consoleShutdownOnce.CompareAndSwap(0, 1) {
				applog.NoteShutdown("console Ctrl+C / Ctrl+Break")
				cancel()
			}
			return 1
		case ctrlLogoffEvent, ctrlShutdownEvent:
			if consoleShutdownOnce.CompareAndSwap(0, 1) {
				if ctrlType == ctrlShutdownEvent {
					applog.NoteShutdown("Windows is shutting down or restarting (CTRL_SHUTDOWN_EVENT); Windows allows about 20 s")
				} else {
					applog.NoteShutdown("Windows user logoff (CTRL_LOGOFF_EVENT)")
				}
				cancel()
			}
			holdUntilChainstateFlushed()
			return 1
		case ctrlCloseEvent:
			if trayMinimizeOnClose.Load() && !consoleFromParent {
				hideConsoleWindow()
				return 1
			}
			if consoleShutdownOnce.CompareAndSwap(0, 1) {
				applog.NoteShutdown("console window closed (CTRL_CLOSE_EVENT)")
				_, _ = fmt.Fprintln(os.Stderr, "DogeGo: console closing - saving mempool/UTXO and stopping (do not force-kill in Task Manager)")
				cancel()
			}
			holdUntilChainstateFlushed()
			return 1
		default:
			return 0
		}
	})
	_, _, err := setConsoleCtrlHandler.Call(cb, 1)
	if err != syscall.Errno(0) {
		_, _ = fmt.Fprintf(os.Stderr, "DogeGo: console shutdown hook: %v\n", err)
	}
	holdRunningMutex()
	installSessionEndWindow(cancel)
}

// holdUntilChainstateFlushed keeps the handler busy while the shutdown flush runs.
// For close, logoff and system shutdown, Windows ends the process as soon as the
// handler returns, which cut the chainstate flush off mid-write.
func holdUntilChainstateFlushed() {
	node.WaitForChainstateShutdownFlush(node.ChainstateShutdownFlushBudget)
}
