// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build linux

package node

import "syscall"

// systemFreeMemoryMB returns available memory in megabytes, or -1 on failure.
// A cgroup memory.high / memory.max tighter than host free RAM wins, so auto
// dbcache does not size from RAM the container is not allowed to use.
func systemFreeMemoryMB() int64 {
	return applyCgroupToFreeMB(hostFreeMemoryMB())
}

// hostFreeMemoryMB is physical free RAM from sysinfo, ignoring cgroup limits.
func hostFreeMemoryMB() int64 {
	var info syscall.Sysinfo_t
	if err := syscall.Sysinfo(&info); err != nil {
		return -1
	}
	unit := uint64(info.Unit)
	if unit == 0 {
		unit = 1
	}
	free := uint64(info.Freeram) * unit
	return int64(free / (1024 * 1024))
}

// systemTotalMemoryMB returns the memory budget in megabytes, or -1 on failure.
// This is physical RAM, lowered to the cgroup limit when systemd (or another
// cgroup) sets memory.high or memory.max below the machine size.
func systemTotalMemoryMB() int64 {
	return applyCgroupToTotalMB(hostTotalMemoryMB())
}

// hostTotalMemoryMB is physical RAM from sysinfo, ignoring cgroup limits.
func hostTotalMemoryMB() int64 {
	var info syscall.Sysinfo_t
	if err := syscall.Sysinfo(&info); err != nil {
		return -1
	}
	unit := uint64(info.Unit)
	if unit == 0 {
		unit = 1
	}
	total := uint64(info.Totalram) * unit
	return int64(total / (1024 * 1024))
}
