// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package mining

import (
	"fmt"

	"dogego/applog"
)

// tryInitGPU loads OpenCL.dll, builds the embedded scrypt kernels, probes scratchpad
// strategy, and runs the known-vector verify. Returns ok=false so Search uses CPU when
// OpenCL is missing, build fails, probe fails, or scrypt verify fails.
func tryInitGPU() (hasher, DeviceInfo, bool) {
	ctx, err := initializeOpenCL()
	if err != nil {
		applog.Line("mining", "OpenCL init unavailable: "+err.Error())
		return nil, DeviceInfo{}, false
	}
	if ctx == nil || !ctx.initialized || ctx.deviceType != "GPU" {
		if ctx != nil {
			ctx.cleanupOpenCL()
		}
		return nil, DeviceInfo{}, false
	}
	if ctx.scryptVerifyFailed {
		applog.Line("mining", "OpenCL GPU present but scrypt self-test failed; PreferGPU will use CPU")
		ctx.cleanupOpenCL()
		return nil, DeviceInfo{}, false
	}
	if ctx.probeFailed || ctx.maxScratchpadBuf == 0 {
		applog.Line("mining", "OpenCL GPU present but scratchpad probe failed; PreferGPU will use CPU")
		ctx.cleanupOpenCL()
		return nil, DeviceInfo{}, false
	}
	if ctx.kernel == 0 && !(ctx.useSplitKernelPath && ctx.kernelFill != 0 && ctx.kernelMix != 0) {
		applog.Line("mining", "OpenCL program built but no usable scrypt kernels; PreferGPU will use CPU")
		ctx.cleanupOpenCL()
		return nil, DeviceInfo{}, false
	}

	h := &openclHasher{ctx: ctx}
	info := h.Info()
	path := "mine_scrypt"
	if ctx.useSplitKernelPath {
		path = "scrypt_fill+scrypt_mix"
	}
	applog.Line("mining", fmt.Sprintf("OpenCL GPU hasher ready: %s (%s)", info.Name, path))
	return h, info, true
}
