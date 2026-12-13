//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import (
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const (
	attachParentProcess = ^uint32(0) // ATTACH_PARENT_PROCESS
	stdioLogMaxBytes    = 16 << 20
)

// consoleFromParent is true when the windowless build borrowed the console of the
// terminal that launched it. That window belongs to the user's shell, so it must
// never be hidden or treated as DogeGo's own console.
var consoleFromParent bool

func init() {
	setupWindowsStdio()
}

// setupWindowsStdio gives the GUI-subsystem build (-H=windowsgui, no console window)
// working stdout/stderr. From a terminal it attaches to that console so CLI commands
// still print; from Explorer, Task Scheduler or the Run key it appends to a log file
// so panics and DogeGo: lines are kept and child processes get valid handles.
func setupWindowsStdio() {
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	if hwnd, _, _ := kernel32.NewProc("GetConsoleWindow").Call(); hwnd != 0 {
		return
	}
	outOK := stdHandleUsable(windows.STD_OUTPUT_HANDLE)
	errOK := stdHandleUsable(windows.STD_ERROR_HANDLE)
	if outOK && errOK {
		return
	}
	if r, _, _ := kernel32.NewProc("AttachConsole").Call(uintptr(attachParentProcess)); r != 0 {
		if con, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
			consoleFromParent = true
			setStdio(con, outOK, errOK)
			return
		}
	}
	if f := openStdioLog(); f != nil {
		setStdio(f, outOK, errOK)
	}
}

func stdHandleUsable(which uint32) bool {
	h, err := windows.GetStdHandle(which)
	return err == nil && h != 0 && h != windows.InvalidHandle
}

func setStdio(f *os.File, keepOut, keepErr bool) {
	h := windows.Handle(f.Fd())
	if !keepOut {
		_ = windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, h)
		os.Stdout = f
	}
	if !keepErr {
		_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, h)
		os.Stderr = f
		log.SetOutput(f)
	}
}

// stdioLogPath is where the windowless build writes stdout/stderr when no terminal is attached.
func stdioLogPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "DogeGo", "logs", "dogego-stdio.log")
}

func openStdioLog() *os.File {
	path := stdioLogPath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil
	}
	if st, err := os.Stat(path); err == nil && st.Size() > stdioLogMaxBytes {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}
	return f
}
