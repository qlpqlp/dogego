// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build darwin

package node

import "golang.org/x/sys/unix"

// systemFreeMemoryMB returns an estimate of available RAM in megabytes, or -1
// when the sysctl counters cannot be read. Available is free + inactive +
// speculative pages, which is what auto dbcache should size from.
func systemFreeMemoryMB() int64 {
	page, err := unix.SysctlUint64("hw.pagesize")
	if err != nil || page == 0 {
		return -1
	}
	var pages uint64
	ok := false
	for _, name := range []string{"vm.page_free_count", "vm.page_inactive_count", "vm.page_speculative_count"} {
		n, err := unix.SysctlUint64(name)
		if err != nil {
			continue
		}
		ok = true
		pages += n
	}
	if !ok {
		return -1
	}
	return int64(pages * page / (1024 * 1024))
}

// hostTotalMemoryMB returns physical RAM from hw.memsize, or -1 on failure.
func hostTotalMemoryMB() int64 {
	v, err := unix.SysctlUint64("hw.memsize")
	if err != nil || v == 0 {
		return -1
	}
	return int64(v / (1024 * 1024))
}

// systemTotalMemoryMB returns physical RAM in megabytes, or -1 on failure.
func systemTotalMemoryMB() int64 { return hostTotalMemoryMB() }
