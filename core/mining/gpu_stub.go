// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build !windows

package mining

func tryInitGPU() (hasher, DeviceInfo, bool) {
	return nil, DeviceInfo{}, false
}
