// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build !windows && !linux && !darwin

package node

// systemFreeMemoryMB is unavailable on this platform (falls back to DefaultDBCacheMB).
func systemFreeMemoryMB() int64 { return -1 }

// hostTotalMemoryMB is unavailable on this platform.
func hostTotalMemoryMB() int64 { return -1 }

// systemTotalMemoryMB is unavailable on this platform.
func systemTotalMemoryMB() int64 { return -1 }
