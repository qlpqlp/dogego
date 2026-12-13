//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import (
	"context"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"dogego/applog"
)

// runningMutexName must match AppMutex / CheckForMutexes in packaging/windows/dogego.iss.
const runningMutexName = "DogeGoNodeRunning"

const (
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
)

var (
	user32                         = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassExW           = user32.NewProc("RegisterClassExW")
	procCreateWindowExW            = user32.NewProc("CreateWindowExW")
	procDefWindowProcW             = user32.NewProc("DefWindowProcW")
	procGetMessageW                = user32.NewProc("GetMessageW")
	procTranslateMessage           = user32.NewProc("TranslateMessage")
	procDispatchMessageW           = user32.NewProc("DispatchMessageW")
	procShutdownBlockReasonCreate  = user32.NewProc("ShutdownBlockReasonCreate")
	procShutdownBlockReasonDestroy = user32.NewProc("ShutdownBlockReasonDestroy")

	runningMutex windows.Handle
	sessionEndCb uintptr
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
	Private uint32
}

// holdRunningMutex lets the installer and uninstaller wait for a running node to stop
// before replacing dogego.exe.
func holdRunningMutex() {
	if runningMutex != 0 {
		return
	}
	name, err := windows.UTF16PtrFromString(runningMutexName)
	if err != nil {
		return
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err == nil || err == windows.ERROR_ALREADY_EXISTS {
		runningMutex = h
	}
}

// installSessionEndWindow handles logoff, restart and shutdown for the windowless
// build. Console control events (CTRL_LOGOFF/CTRL_SHUTDOWN) only reach processes
// with a console, so without this window Windows would end the node mid-flush.
// The window is top-level but never shown: message-only windows do not receive
// WM_QUERYENDSESSION.
func installSessionEndWindow(cancel context.CancelFunc) {
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		hwnd := createSessionEndWindow(cancel)
		close(ready)
		if hwnd == 0 {
			return
		}
		var m winMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	<-ready
}

func createSessionEndWindow(cancel context.CancelFunc) uintptr {
	className, _ := windows.UTF16PtrFromString("DogeGoSessionEnd")
	title, _ := windows.UTF16PtrFromString("DogeGo")
	reason, _ := windows.UTF16PtrFromString("DogeGo is saving Dogecoin chain data. Please wait.")
	var inst windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &inst)
	sessionEndCb = syscall.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr {
		switch msg {
		case wmQueryEndSession:
			_, _, _ = procShutdownBlockReasonCreate.Call(hwnd, uintptr(unsafe.Pointer(reason)))
			return 1
		case wmEndSession:
			if wParam != 0 {
				if consoleShutdownOnce.CompareAndSwap(0, 1) {
					applog.NoteShutdown("Windows session ending (WM_ENDSESSION); saving chain data")
					cancel()
				}
				holdUntilChainstateFlushed()
			}
			_, _, _ = procShutdownBlockReasonDestroy.Call(hwnd)
			return 0
		}
		r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
		return r
	})
	wc := wndClassEx{
		WndProc:   sessionEndCb,
		Instance:  inst,
		ClassName: className,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return 0
	}
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0,
		0, 0, uintptr(inst), 0,
	)
	return hwnd
}
