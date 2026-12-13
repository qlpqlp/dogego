// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build darwin

package mempressure

import (
	"runtime/metrics"

	"golang.org/x/sys/unix"
)

func systemTotalMemoryBytes() int64 {
	v, err := unix.SysctlUint64("hw.memsize")
	if err != nil || v == 0 {
		return -1
	}
	return int64(v)
}

func systemAvailableMemoryBytes() int64 {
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
	return int64(pages * page)
}

// processRSSBytes reports the Go runtime's accounted memory.
// Default macOS builds use CGO_ENABLED=0, so libproc task_info (true resident
// size) is not linked. This value still lets the governor trim caches. It does
// not include memory allocated outside the Go runtime.
func processRSSBytes() int64 {
	sample := []metrics.Sample{{Name: "/memory/classes/total:bytes"}}
	metrics.Read(sample)
	if sample[0].Value.Kind() == metrics.KindUint64 && sample[0].Value.Uint64() > 0 {
		return int64(sample[0].Value.Uint64())
	}
	return -1
}
