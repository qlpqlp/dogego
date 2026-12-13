// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build !windows && !linux && !darwin

package mempressure

func systemTotalMemoryBytes() int64     { return -1 }
func systemAvailableMemoryBytes() int64 { return -1 }
func processRSSBytes() int64            { return -1 }
