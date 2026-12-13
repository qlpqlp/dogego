//go:build windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Native Windows picker through the Common Item Dialog (IFileOpenDialog), the
// same modern dialog Explorer and every current app use. FOS_PICKFOLDERS gives
// the folder variant with the normal navigation pane instead of the old
// SHBrowseForFolder tree. Pure syscall, no cgo.
//
// The node is a background process without a window of its own, so Windows
// will not let the dialog take the foreground by itself; it would open behind
// the browser and look like nothing happened. A watcher goroutine finds the
// dialog window on the dialog thread, raises it, and posts WM_CLOSE when the
// browser abandons the request (tab closed, page reloaded) so no orphan
// dialogs pile up.

var (
	ole32                           = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx              = ole32.NewProc("CoInitializeEx")
	procCoUninitialize              = ole32.NewProc("CoUninitialize")
	procCoCreateInstance            = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree               = ole32.NewProc("CoTaskMemFree")
	procSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")

	pickUser32                   = syscall.NewLazyDLL("user32.dll")
	pickKernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentThreadId       = pickKernel32.NewProc("GetCurrentThreadId")
	procGetCurrentProcessId      = pickKernel32.NewProc("GetCurrentProcessId")
	procEnumThreadWindows        = pickUser32.NewProc("EnumThreadWindows")
	procEnumWindows              = pickUser32.NewProc("EnumWindows")
	procGetClassNameW            = pickUser32.NewProc("GetClassNameW")
	procGetWindowTextW           = pickUser32.NewProc("GetWindowTextW")
	procIsWindowVisible          = pickUser32.NewProc("IsWindowVisible")
	procIsWindow                 = pickUser32.NewProc("IsWindow")
	procSetWindowPos             = pickUser32.NewProc("SetWindowPos")
	procSetForegroundWindow      = pickUser32.NewProc("SetForegroundWindow")
	procAllowSetForegroundWindow = pickUser32.NewProc("AllowSetForegroundWindow")
	procBringWindowToTop         = pickUser32.NewProc("BringWindowToTop")
	procGetForegroundWindow      = pickUser32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = pickUser32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput        = pickUser32.NewProc("AttachThreadInput")
	procPostMessageW             = pickUser32.NewProc("PostMessageW")
)

const (
	swpNoSize       = 0x1
	swpNoMove       = 0x2
	swpShowWindow   = 0x40
	wmClose         = 0x10
	dialogClassName = "#32770"
)

var hwndTopmost = ^uintptr(0) // HWND_TOPMOST (-1)

// activePickHwnd is the window handle of the dialog currently on screen (0 if none).
var activePickHwnd atomic.Uintptr

// enumFoundHwnd receives the first dialog window seen by the enumeration
// callback. Only one dialog exists at a time (pickMu), so a single slot is enough.
var enumFoundHwnd atomic.Uintptr

// pickSearchTitle is the caption passed to IFileOpenDialog::SetTitle. The
// modern dialog is not always class #32770, so the watcher also matches this title.
var pickSearchTitle atomic.Value

var enumThreadWindowsCb = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	var cls [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&cls[0])), uintptr(len(cls)))
	if n > 0 && syscall.UTF16ToString(cls[:n]) == dialogClassName {
		enumFoundHwnd.Store(hwnd)
		return 0
	}
	return 1
})

func findDialogWindow(tid uint32) uintptr {
	enumFoundHwnd.Store(0)
	_, _, _ = procEnumThreadWindows.Call(uintptr(tid), enumThreadWindowsCb, 0)
	return enumFoundHwnd.Load()
}

func windowText(hwnd uintptr) string {
	var buf [256]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func windowClass(hwnd uintptr) string {
	var cls [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&cls[0])), uintptr(len(cls)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(cls[:n])
}

var enumProcessWindowsCb = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	var wpid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
	cur, _, _ := procGetCurrentProcessId.Call()
	if uint32(cur) != wpid {
		return 1
	}
	want, _ := pickSearchTitle.Load().(string)
	title := windowText(hwnd)
	if windowClass(hwnd) == dialogClassName || (want != "" && title != "" && strings.Contains(title, want)) {
		enumFoundHwnd.Store(hwnd)
		return 0
	}
	return 1
})

// findProcessDialog finds the file dialog anywhere in this process. IFileOpenDialog
// sometimes hosts the window off the COM thread, so the thread enum misses it and
// the dialog stays behind the browser.
func findProcessDialog() uintptr {
	enumFoundHwnd.Store(0)
	_, _, _ = procEnumWindows.Call(enumProcessWindowsCb, 0)
	return enumFoundHwnd.Load()
}

func windowAlive(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindow.Call(hwnd)
	return r != 0
}

// raiseWindow brings hwnd in front of the browser. The dialog is pinned
// HWND_TOPMOST while it is open (always honored, even for background
// processes), and SetForegroundWindow is attempted after attaching this thread
// and the dialog thread to the foreground window's input queue, which is what
// lets a background process take activation. Must run on a locked OS thread.
func raiseWindow(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	_, _, _ = procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	dlgTid, _, _ := procGetWindowThreadProcessId.Call(hwnd, 0)
	curTid, _, _ := procGetCurrentThreadId.Call()
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == hwnd {
		return true
	}
	var fgTid uintptr
	if fg != 0 {
		fgTid, _, _ = procGetWindowThreadProcessId.Call(fg, 0)
	}
	attachedCur, attachedDlg := false, false
	if fgTid != 0 && fgTid != curTid {
		r, _, _ := procAttachThreadInput.Call(curTid, fgTid, 1)
		attachedCur = r != 0
	}
	if fgTid != 0 && fgTid != dlgTid {
		r, _, _ := procAttachThreadInput.Call(dlgTid, fgTid, 1)
		attachedDlg = r != 0
	}
	_, _, _ = procBringWindowToTop.Call(hwnd)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	if attachedDlg {
		_, _, _ = procAttachThreadInput.Call(dlgTid, fgTid, 0)
	}
	if attachedCur {
		_, _, _ = procAttachThreadInput.Call(curTid, fgTid, 0)
	}
	now, _, _ := procGetForegroundWindow.Call()
	return now == hwnd
}

// watchDialog runs beside IFileOpenDialog::Show: it keeps the dialog above the
// browser for as long as it is open, and closes it if the HTTP request is
// abandoned. shown is closed by the caller when Show returns.
func watchDialog(ctx context.Context, tid uint32, shown <-chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var hwnd uintptr
	defer func() { activePickHwnd.Store(0) }()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-shown:
			return
		case <-ctx.Done():
			if windowAlive(hwnd) {
				postClose(hwnd)
			}
			return
		case <-ticker.C:
			// Prefer a visible window. A hidden #32770 can exist before the
			// real file dialog is shown, and raising that one leaves the
			// picker behind the browser.
			next := findProcessDialog()
			if next == 0 {
				next = findDialogWindow(tid)
			}
			if next != 0 {
				hwnd = next
			}
			if !windowAlive(hwnd) {
				continue
			}
			activePickHwnd.Store(hwnd)
			if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
				continue
			}
			raiseWindow(hwnd)
		}
	}
}

func postClose(hwnd uintptr) {
	if r, _, _ := procIsWindow.Call(hwnd); r != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
}

func init() {
	pickFocusActive = func() {
		if h := activePickHwnd.Load(); h != 0 {
			if r, _, _ := procIsWindow.Call(h); r != 0 {
				runtime.LockOSThread()
				raiseWindow(h)
				runtime.UnlockOSThread()
			}
		}
	}
}

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidFileOpenDialog = comGUID{0xDC1C5A9C, 0xE88A, 0x4DDE, [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidIFileOpenDialog  = comGUID{0xD57C7288, 0xD4AD, 0x4768, [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidIShellItem       = comGUID{0x43826D1E, 0xE718, 0x42EE, [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

const (
	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1
	sigdnFilesysPath        = 0x80058000

	fosNoChangeDir     = 0x8
	fosPickFolders     = 0x20
	fosForceFileSystem = 0x40
	fosPathMustExist   = 0x800
	fosFileMustExist   = 0x1000
	fosDontAddToRecent = 0x2000000
	hresultCanceled    = 0x800704C7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)
	rpcEChangedMode    = 0x80010106 // COM already initialized with another model on this thread
)

// IUnknown + IModalWindow + IFileDialog + IFileOpenDialog vtable layout.
type iFileOpenDialogVtbl struct {
	QueryInterface      uintptr
	AddRef              uintptr
	Release             uintptr
	Show                uintptr
	SetFileTypes        uintptr
	SetFileTypeIndex    uintptr
	GetFileTypeIndex    uintptr
	Advise              uintptr
	Unadvise            uintptr
	SetOptions          uintptr
	GetOptions          uintptr
	SetDefaultFolder    uintptr
	SetFolder           uintptr
	GetFolder           uintptr
	GetCurrentSelection uintptr
	SetFileName         uintptr
	GetFileName         uintptr
	SetTitle            uintptr
	SetOkButtonLabel    uintptr
	SetFileNameLabel    uintptr
	GetResult           uintptr
	AddPlace            uintptr
	SetDefaultExtension uintptr
	Close               uintptr
	SetClientGuid       uintptr
	ClearClientData     uintptr
	SetFilter           uintptr
	GetResults          uintptr
	GetSelectedItems    uintptr
}

type iFileOpenDialog struct {
	vtbl *iFileOpenDialogVtbl
}

type iShellItemVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	BindToHandler  uintptr
	GetParent      uintptr
	GetDisplayName uintptr
	GetAttributes  uintptr
	Compare        uintptr
}

type iShellItem struct {
	vtbl *iShellItemVtbl
}

type comdlgFilterSpec struct {
	Name *uint16
	Spec *uint16
}

func hrFailed(hr uintptr) bool { return int32(hr) < 0 }

func hrError(what string, hr uintptr) error {
	return fmt.Errorf("%s: HRESULT 0x%08X", what, uint32(hr))
}

func pickDialogAvailable() bool { return true }

func pickDialogPlatform(ctx context.Context, opts pickOptions) (string, error) {
	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		// COM apartment state is per thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, err := showFileOpenDialog(ctx, opts)
		done <- result{p, err}
	}()
	// When ctx ends, watchDialog posts WM_CLOSE and Show returns canceled, so
	// waiting here keeps the pick lock held until the dialog is really gone.
	r := <-done
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return r.path, r.err
}

func showFileOpenDialog(ctx context.Context, opts pickOptions) (string, error) {
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if hrFailed(hr) && uint32(hr) != rpcEChangedMode {
		return "", hrError("CoInitializeEx", hr)
	}
	if uint32(hr) != rpcEChangedMode {
		defer procCoUninitialize.Call()
	}

	var dlg *iFileOpenDialog
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOpenDialog)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIFileOpenDialog)),
		uintptr(unsafe.Pointer(&dlg)),
	)
	if hrFailed(hr) || dlg == nil {
		return "", hrError("CoCreateInstance(FileOpenDialog)", hr)
	}
	defer syscall.SyscallN(dlg.vtbl.Release, uintptr(unsafe.Pointer(dlg)))

	var options uintptr
	hr, _, _ = syscall.SyscallN(dlg.vtbl.GetOptions, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&options)))
	if hrFailed(hr) {
		return "", hrError("GetOptions", hr)
	}
	options |= fosForceFileSystem | fosPathMustExist | fosNoChangeDir | fosDontAddToRecent
	if opts.Kind == pickFolder {
		options |= fosPickFolders
	} else {
		options |= fosFileMustExist
	}
	hr, _, _ = syscall.SyscallN(dlg.vtbl.SetOptions, uintptr(unsafe.Pointer(dlg)), options)
	if hrFailed(hr) {
		return "", hrError("SetOptions", hr)
	}

	if opts.Title != "" {
		if title, err := syscall.UTF16PtrFromString(opts.Title); err == nil {
			_, _, _ = syscall.SyscallN(dlg.vtbl.SetTitle, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(title)))
		}
	}

	if opts.Kind == pickFile {
		var specs []comdlgFilterSpec
		if opts.FilterName != "" && opts.FilterPattern != "" {
			n, err1 := syscall.UTF16PtrFromString(opts.FilterName)
			s, err2 := syscall.UTF16PtrFromString(opts.FilterPattern)
			if err1 == nil && err2 == nil {
				specs = append(specs, comdlgFilterSpec{Name: n, Spec: s})
			}
		}
		allName, _ := syscall.UTF16PtrFromString("All files")
		allSpec, _ := syscall.UTF16PtrFromString("*.*")
		specs = append(specs, comdlgFilterSpec{Name: allName, Spec: allSpec})
		hr, _, _ = syscall.SyscallN(dlg.vtbl.SetFileTypes, uintptr(unsafe.Pointer(dlg)), uintptr(len(specs)), uintptr(unsafe.Pointer(&specs[0])))
		if hrFailed(hr) {
			return "", hrError("SetFileTypes", hr)
		}
		_, _, _ = syscall.SyscallN(dlg.vtbl.SetFileTypeIndex, uintptr(unsafe.Pointer(dlg)), 1)
		runtime.KeepAlive(specs)
	}

	if opts.StartDir != "" {
		if start, err := syscall.UTF16PtrFromString(opts.StartDir); err == nil {
			var folder *iShellItem
			hr, _, _ = procSHCreateItemFromParsingName.Call(
				uintptr(unsafe.Pointer(start)),
				0,
				uintptr(unsafe.Pointer(&iidIShellItem)),
				uintptr(unsafe.Pointer(&folder)),
			)
			if !hrFailed(hr) && folder != nil {
				_, _, _ = syscall.SyscallN(dlg.vtbl.SetFolder, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(folder)))
				_, _, _ = syscall.SyscallN(folder.vtbl.Release, uintptr(unsafe.Pointer(folder)))
			}
		}
	}

	if opts.Title != "" {
		pickSearchTitle.Store(opts.Title)
	}
	// A background node cannot take the foreground unless Windows allows it.
	// ASFW_ANY is all-ones. The watcher then pins the dialog HWND_TOPMOST.
	_, _, _ = procAllowSetForegroundWindow.Call(^uintptr(0))
	tid, _, _ := procGetCurrentThreadId.Call()
	shown := make(chan struct{})
	go watchDialog(ctx, uint32(tid), shown)
	hr, _, _ = syscall.SyscallN(dlg.vtbl.Show, uintptr(unsafe.Pointer(dlg)), 0)
	close(shown)
	if uint32(hr) == hresultCanceled {
		return "", errPickCanceled
	}
	if hrFailed(hr) {
		return "", hrError("Show", hr)
	}

	var item *iShellItem
	hr, _, _ = syscall.SyscallN(dlg.vtbl.GetResult, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&item)))
	if hrFailed(hr) || item == nil {
		return "", hrError("GetResult", hr)
	}
	defer syscall.SyscallN(item.vtbl.Release, uintptr(unsafe.Pointer(item)))

	var pathPtr *uint16
	hr, _, _ = syscall.SyscallN(item.vtbl.GetDisplayName, uintptr(unsafe.Pointer(item)), sigdnFilesysPath, uintptr(unsafe.Pointer(&pathPtr)))
	if hrFailed(hr) || pathPtr == nil {
		return "", hrError("GetDisplayName", hr)
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(pathPtr)))
	path := strings.TrimSpace(utf16PtrToString(pathPtr))
	if path == "" {
		return "", errPickCanceled
	}
	return path, nil
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for ptr := unsafe.Pointer(p); *(*uint16)(ptr) != 0; n++ {
		ptr = unsafe.Pointer(uintptr(ptr) + 2)
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}
