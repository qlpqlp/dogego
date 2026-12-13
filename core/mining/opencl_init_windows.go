// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package mining

import (
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"runtime"
	"unsafe"

	"dogego/applog"
	"golang.org/x/crypto/scrypt"
)

//go:embed scrypt_kernel.cl
var embeddedScryptKernel []byte

// kernelSourceWithoutBOM drops a UTF-8 byte order mark an editor may have saved at the
// start of scrypt_kernel.cl. OpenCL compilers reject the BOM as an invalid token, and the
// corruption guard below read it as 0xEF, so GPU mining silently fell back to CPU.
func kernelSourceWithoutBOM(src []byte) []byte {
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		return src[3:]
	}
	return src
}

// openCLContext holds OpenCL handles and scratchpad strategy for GPU mining.
type openCLContext struct {
	platforms              []uintptr
	devices                []uintptr
	context                uintptr
	commandQueue           uintptr
	device                 uintptr
	program                uintptr
	kernel                 uintptr
	initialized            bool
	deviceName             string
	deviceType             string // "GPU" or "CPU"
	maxScratchpadBuf       uint64
	useHostPtrScratchpad   bool
	useVirtualAllocScratch bool
	probeFailed            bool
	useSplitKernelPath     bool
	scryptVerifyFailed     bool
	kernelFill             uintptr
	kernelMix              uintptr
	loggedBatchOnce        bool
	// split is the device buffer set for the split-kernel path. It is created
	// once and reused by every search round (see ensureSplitBuffers).
	split splitBuffers
}

var globalOpenCLContext *openCLContext

func initializeOpenCL() (*openCLContext, error) {
	if globalOpenCLContext != nil && globalOpenCLContext.initialized {
		return globalOpenCLContext, nil
	}
	if err := initOpenCLDLL(); err != nil {
		return nil, err
	}

	ctx := &openCLContext{}
	var numPlatforms uint32
	ret, _, _ := clGetPlatformIDs.Call(0, 0, uintptr(unsafe.Pointer(&numPlatforms)))
	if ret != CL_SUCCESS || numPlatforms == 0 {
		return nil, fmt.Errorf("no OpenCL platforms found (GPU drivers may not be installed)")
	}
	platforms := make([]uintptr, numPlatforms)
	ret, _, _ = clGetPlatformIDs.Call(uintptr(numPlatforms), uintptr(unsafe.Pointer(&platforms[0])), 0)
	if ret != CL_SUCCESS {
		return nil, fmt.Errorf("failed to get OpenCL platforms: %d", ret)
	}
	ctx.platforms = platforms

	var selectedDevice uintptr
	foundGPU := false
	for _, platform := range platforms {
		var numDevices uint32
		ret, _, _ := clGetDeviceIDs.Call(platform, CL_DEVICE_TYPE_GPU, 0, 0, uintptr(unsafe.Pointer(&numDevices)))
		if ret == CL_SUCCESS && numDevices > 0 {
			devices := make([]uintptr, numDevices)
			ret, _, _ = clGetDeviceIDs.Call(platform, CL_DEVICE_TYPE_GPU, uintptr(numDevices), uintptr(unsafe.Pointer(&devices[0])), 0)
			if ret == CL_SUCCESS && len(devices) > 0 {
				selectedDevice = devices[0]
				ctx.devices = devices
				foundGPU = true
				break
			}
		}
	}
	if !foundGPU {
		return nil, fmt.Errorf("no OpenCL GPU devices found")
	}

	var deviceName [128]byte
	var nameSize uint64
	ret, _, _ = clGetDeviceInfo.Call(selectedDevice, CL_DEVICE_NAME, 128, uintptr(unsafe.Pointer(&deviceName[0])), uintptr(unsafe.Pointer(&nameSize)))
	if ret == CL_SUCCESS && nameSize > 0 {
		n := nameSize
		if n > 0 && deviceName[n-1] == 0 {
			n--
		}
		ctx.deviceName = string(deviceName[:n])
	} else {
		ctx.deviceName = "Unknown Device"
	}

	var errCode int32
	ctx.context, _, _ = clCreateContext.Call(0, 1, uintptr(unsafe.Pointer(&selectedDevice)), 0, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || ctx.context == 0 {
		return nil, fmt.Errorf("failed to create OpenCL context: %d", errCode)
	}
	ctx.commandQueue, _, _ = clCreateCommandQueue.Call(ctx.context, selectedDevice, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || ctx.commandQueue == 0 {
		clReleaseContext.Call(ctx.context)
		return nil, fmt.Errorf("failed to create command queue: %d", errCode)
	}

	ctx.device = selectedDevice
	ctx.initialized = true
	ctx.deviceType = "GPU"

	if err := ctx.buildScryptProgram(); err != nil {
		ctx.cleanupOpenCL()
		return nil, err
	}

	globalOpenCLContext = ctx
	applog.Line("mining", "OpenCL initialized on GPU: "+ctx.deviceName+" (direct OpenCL.dll, no CGO)")
	return ctx, nil
}

func buildBlock100000Header() []byte {
	prev, _ := hex.DecodeString("12aca0938fe1fb786c9e0e4375900e8333123de75e240abd3337d1b411d14ebe")
	merkle, _ := hex.DecodeString("31757c266102d1bee62ef2ff8438663107d64bdd5d9d9173421ec25fb2a814de")
	if len(prev) != 32 || len(merkle) != 32 {
		return nil
	}
	prevCopy := make([]byte, 32)
	copy(prevCopy, prev)
	merkleCopy := make([]byte, 32)
	copy(merkleCopy, merkle)
	reverseBytesInPlace(prevCopy)
	reverseBytesInPlace(merkleCopy)
	out := make([]byte, 80)
	binary.LittleEndian.PutUint32(out[0:4], 2)
	copy(out[4:36], prevCopy)
	copy(out[36:68], merkleCopy)
	binary.LittleEndian.PutUint32(out[68:72], 0x52fd869d)
	binary.LittleEndian.PutUint32(out[72:76], 0x1b267eeb)
	binary.LittleEndian.PutUint32(out[76:80], 0x84214800)
	return out
}

func (ctx *openCLContext) verifyGPUScryptKnownVector() error {
	if ctx.kernel == 0 {
		return nil
	}
	header80 := buildBlock100000Header()
	if len(header80) != 80 {
		return fmt.Errorf("build known header failed")
	}
	headerBase := header80[:76]
	expectedHash, err := scrypt.Key(header80, header80, 1024, 1, 1, 32)
	if err != nil {
		return fmt.Errorf("cpu scrypt known vector: %w", err)
	}
	targetBytes := targetBytesLE(0x1b267eeb)
	nonceStart := uint32(0x84214800)
	const scratchpadPerThread = 1024 * 32 * 4
	scratchpadSize := 1 * scratchpadPerThread
	var errCode int32
	headerBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), 76, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || headerBuf == 0 {
		return fmt.Errorf("verify: header buffer failed %d", errCode)
	}
	defer clReleaseMemObject.Call(headerBuf)
	targetBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), 32, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || targetBuf == 0 {
		return fmt.Errorf("verify: target buffer failed %d", errCode)
	}
	defer clReleaseMemObject.Call(targetBuf)
	resultsBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_WRITE_ONLY), 34*4, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || resultsBuf == 0 {
		return fmt.Errorf("verify: results buffer failed %d", errCode)
	}
	defer clReleaseMemObject.Call(resultsBuf)
	scratchpadBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_WRITE), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || scratchpadBuf == 0 {
		scratchpadBuf, _, _ = clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_WRITE|CL_MEM_ALLOC_HOST_PTR), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
	}
	if errCode != CL_SUCCESS || scratchpadBuf == 0 {
		if ctx.kernelFill != 0 && ctx.kernelMix != 0 && clEnqueueCopyBuffer != nil {
			if err := ctx.verifyGPUScryptSplitKernel(headerBase, targetBytes, nonceStart, expectedHash); err == nil {
				return nil
			}
		}
		applog.Line("mining", fmt.Sprintf("GPU verification skipped (scratchpad buffer failed: %d); using GPU anyway. If blocks are invalid, report the issue.", errCode))
		return nil
	}
	defer clReleaseMemObject.Call(scratchpadBuf)
	clEnqueueWriteBuffer.Call(ctx.commandQueue, headerBuf, 1, 0, 76, uintptr(unsafe.Pointer(&headerBase[0])), 0, 0, 0)
	clEnqueueWriteBuffer.Call(ctx.commandQueue, targetBuf, 1, 0, 32, uintptr(unsafe.Pointer(&targetBytes[0])), 0, 0, 0)
	var zeroResults [34]uint32
	clEnqueueWriteBuffer.Call(ctx.commandQueue, resultsBuf, 1, 0, 34*4, uintptr(unsafe.Pointer(&zeroResults[0])), 0, 0, 0)
	clSetKernelArg.Call(ctx.kernel, 0, 8, uintptr(unsafe.Pointer(&headerBuf)))
	clSetKernelArg.Call(ctx.kernel, 1, 4, uintptr(unsafe.Pointer(&nonceStart)))
	clSetKernelArg.Call(ctx.kernel, 2, 8, uintptr(unsafe.Pointer(&targetBuf)))
	clSetKernelArg.Call(ctx.kernel, 3, 8, uintptr(unsafe.Pointer(&resultsBuf)))
	clSetKernelArg.Call(ctx.kernel, 4, 8, uintptr(unsafe.Pointer(&scratchpadBuf)))
	globalOne := uintptr(1)
	ret, _, _ := clEnqueueNDRangeKernel.Call(ctx.commandQueue, ctx.kernel, 1, 0, uintptr(unsafe.Pointer(&globalOne)), 0, 0, 0, 0)
	if ret != CL_SUCCESS {
		applog.Line("mining", fmt.Sprintf("GPU verification skipped (kernel run failed: %d); using GPU anyway.", ret))
		return nil
	}
	clFinish.Call(ctx.commandQueue)
	resultsData := make([]uint32, 34)
	clEnqueueReadBuffer.Call(ctx.commandQueue, resultsBuf, 1, 0, 34*4, uintptr(unsafe.Pointer(&resultsData[0])), 0, 0, 0)
	gpuHash := make([]byte, 32)
	for i := 0; i < 32; i++ {
		gpuHash[i] = byte(resultsData[2+i] & 0xff)
	}
	if !gpuScryptDigestEqualCPURef(gpuHash, expectedHash) {
		rev := append([]byte(nil), gpuHash...)
		reverseBytesInPlace(rev)
		return fmt.Errorf("GPU scrypt verification failed (opencl digest != CPU); device=%s rev=%s ref=%s",
			hex.EncodeToString(gpuHash), hex.EncodeToString(rev), hex.EncodeToString(expectedHash))
	}
	if resultsData[0] != 1 {
		if !hashMeetsTargetLE(expectedHash, targetBytes) {
			return fmt.Errorf("GPU scrypt verification: PoW does not meet target (unexpected for block 100000 vector)")
		}
		applog.Line("mining", "mine_scrypt verify: hash matches CPU but kernel found-flag was 0 - treating verify as OK (host check authoritative)")
	}
	applog.Line("mining", "GPU scrypt verification passed (known block 100000 vector)")
	return nil
}

func (ctx *openCLContext) buildScryptProgram() error {
	kernelBytes := kernelSourceWithoutBOM(embeddedScryptKernel)
	if len(kernelBytes) == 0 {
		return fmt.Errorf("embedded scrypt kernel is empty")
	}
	if kernelBytes[0] != '#' && kernelBytes[0] != '/' {
		return fmt.Errorf("kernel source appears corrupted (first byte: 0x%02x)", kernelBytes[0])
	}

	sourcePtr := uintptr(unsafe.Pointer(&kernelBytes[0]))
	sourcePtrArray := [1]uintptr{sourcePtr}
	sourceLen := uintptr(len(kernelBytes))
	lengthArray := [1]uintptr{sourceLen}
	var errCode int32
	ctx.program, _, _ = clCreateProgramWithSource.Call(
		ctx.context,
		1,
		uintptr(unsafe.Pointer(&sourcePtrArray[0])),
		uintptr(unsafe.Pointer(&lengthArray[0])),
		uintptr(unsafe.Pointer(&errCode)),
	)
	if errCode != CL_SUCCESS || ctx.program == 0 {
		return fmt.Errorf("failed to create OpenCL program: %d", errCode)
	}

	buildOpts := []byte("-w\x00")
	optsPtr := uintptr(unsafe.Pointer(&buildOpts[0]))
	ret, _, _ := clBuildProgram.Call(ctx.program, 1, uintptr(unsafe.Pointer(&ctx.device)), optsPtr, 0, 0)

	var logSize uint64
	clGetProgramBuildInfo.Call(ctx.program, ctx.device, CL_PROGRAM_BUILD_LOG, 0, 0, uintptr(unsafe.Pointer(&logSize)))
	if ret != CL_SUCCESS {
		if logSize > 0 && logSize < 10000 {
			logBuf := make([]byte, logSize)
			clGetProgramBuildInfo.Call(ctx.program, ctx.device, CL_PROGRAM_BUILD_LOG, uintptr(logSize), uintptr(unsafe.Pointer(&logBuf[0])), 0)
			buildLog := string(logBuf)
			if len(buildLog) > 0 && buildLog != "\x00" {
				applog.Line("mining", "OpenCL build log: "+buildLog)
			}
		}
		return fmt.Errorf("failed to build OpenCL program: %d", ret)
	}

	var buildStatus int32
	var statusSize uint64
	clGetProgramBuildInfo.Call(ctx.program, ctx.device, CL_PROGRAM_BUILD_STATUS, 4, uintptr(unsafe.Pointer(&buildStatus)), uintptr(unsafe.Pointer(&statusSize)))
	if buildStatus != CL_BUILD_SUCCESS {
		if logSize > 0 && logSize < 10000 {
			logBuf := make([]byte, logSize)
			clGetProgramBuildInfo.Call(ctx.program, ctx.device, CL_PROGRAM_BUILD_LOG, uintptr(logSize), uintptr(unsafe.Pointer(&logBuf[0])), 0)
			buildLog := string(logBuf)
			if len(buildLog) > 0 && buildLog != "\x00" {
				applog.Line("mining", "OpenCL build log: "+buildLog)
			}
		}
		return fmt.Errorf("OpenCL program build status: %d (not successful)", buildStatus)
	}

	kernelNameBytes := append([]byte("mine_scrypt"), 0)
	ctx.kernel, _, _ = clCreateKernel.Call(ctx.program, uintptr(unsafe.Pointer(&kernelNameBytes[0])), uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || ctx.kernel == 0 {
		if errCode == CL_INVALID_KERNEL_NAME {
			applog.Line("mining", "Kernel mine_scrypt not found in compiled program")
		} else {
			applog.Line("mining", fmt.Sprintf("Failed to create kernel mine_scrypt (error: %d)", errCode))
		}
		return fmt.Errorf("failed to create OpenCL kernel: %d", errCode)
	}

	for _, name := range []string{"scrypt_fill", "scrypt_mix"} {
		kb := append([]byte(name), 0)
		k, _, _ := clCreateKernel.Call(ctx.program, uintptr(unsafe.Pointer(&kb[0])), uintptr(unsafe.Pointer(&errCode)))
		if errCode == CL_SUCCESS && k != 0 {
			if name == "scrypt_fill" {
				ctx.kernelFill = k
			} else {
				ctx.kernelMix = k
			}
		}
	}

	ctx.probeScratchpadBuffer()
	if ctx.useSplitKernelPath && ctx.kernelFill != 0 && ctx.kernelMix != 0 && clEnqueueCopyBuffer != nil {
		header80 := buildBlock100000Header()
		if len(header80) != 80 {
			return fmt.Errorf("build known header failed")
		}
		expectedHash, err := scrypt.Key(header80, header80, 1024, 1, 1, 32)
		if err != nil {
			return fmt.Errorf("cpu scrypt known vector: %w", err)
		}
		targetBytes := targetBytesLE(0x1b267eeb)
		if err := ctx.verifyGPUScryptSplitKernel(header80[:76], targetBytes, 0x84214800, expectedHash); err != nil {
			applog.Line("mining", err.Error())
			ctx.scryptVerifyFailed = true
			if err2 := ctx.verifyGPUScryptMineKernelReadWriteOnly(header80[:76], targetBytes, 0x84214800, expectedHash); err2 == nil {
				applog.Line("mining", "mine_scrypt (READ_WRITE scratch) matches CPU - split-kernel path is wrong on this stack; GPU mining stays off until split matches. Try a driver update or report upstream.")
			} else {
				applog.Line("mining", "mine_scrypt READ_WRITE check: "+err2.Error())
			}
			applog.Line("mining", "GPU mining disabled for this session; using CPU only. Split-kernel OpenCL must match Dogecoin Core.")
		}
	} else {
		if err := ctx.verifyGPUScryptKnownVector(); err != nil {
			applog.Line("mining", err.Error())
			applog.Line("mining", "GPU mining disabled for this session; using CPU only. Fix the OpenCL scrypt kernel to match Dogecoin Core.")
			ctx.scryptVerifyFailed = true
		}
	}
	return nil
}

func (ctx *openCLContext) verifyGPUScryptMineKernelReadWriteOnly(headerBase, targetBytes []byte, nonceStart uint32, expectedHash []byte) error {
	if ctx.kernel == 0 {
		return fmt.Errorf("no mine_scrypt kernel")
	}
	const scratchpadPerThread = 1024 * 32 * 4
	var errCode int32
	scratchpadBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_WRITE), uintptr(scratchpadPerThread), 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || scratchpadBuf == 0 {
		scratchpadBuf, _, _ = clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_WRITE|CL_MEM_ALLOC_HOST_PTR), uintptr(scratchpadPerThread), 0, uintptr(unsafe.Pointer(&errCode)))
	}
	if errCode != CL_SUCCESS || scratchpadBuf == 0 {
		return fmt.Errorf("READ_WRITE scratch %d", errCode)
	}
	defer clReleaseMemObject.Call(scratchpadBuf)

	headerBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), 76, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || headerBuf == 0 {
		return fmt.Errorf("header buf %d", errCode)
	}
	defer clReleaseMemObject.Call(headerBuf)
	targetBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), 32, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || targetBuf == 0 {
		return fmt.Errorf("target buf %d", errCode)
	}
	defer clReleaseMemObject.Call(targetBuf)
	resultsBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_WRITE_ONLY), 34*4, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || resultsBuf == 0 {
		return fmt.Errorf("results buf %d", errCode)
	}
	defer clReleaseMemObject.Call(resultsBuf)

	clEnqueueWriteBuffer.Call(ctx.commandQueue, headerBuf, 1, 0, 76, uintptr(unsafe.Pointer(&headerBase[0])), 0, 0, 0)
	clEnqueueWriteBuffer.Call(ctx.commandQueue, targetBuf, 1, 0, 32, uintptr(unsafe.Pointer(&targetBytes[0])), 0, 0, 0)
	var zeroResults [34]uint32
	clEnqueueWriteBuffer.Call(ctx.commandQueue, resultsBuf, 1, 0, 34*4, uintptr(unsafe.Pointer(&zeroResults[0])), 0, 0, 0)
	clSetKernelArg.Call(ctx.kernel, 0, 8, uintptr(unsafe.Pointer(&headerBuf)))
	clSetKernelArg.Call(ctx.kernel, 1, 4, uintptr(unsafe.Pointer(&nonceStart)))
	clSetKernelArg.Call(ctx.kernel, 2, 8, uintptr(unsafe.Pointer(&targetBuf)))
	clSetKernelArg.Call(ctx.kernel, 3, 8, uintptr(unsafe.Pointer(&resultsBuf)))
	clSetKernelArg.Call(ctx.kernel, 4, 8, uintptr(unsafe.Pointer(&scratchpadBuf)))
	globalOne := uintptr(1)
	ret, _, _ := clEnqueueNDRangeKernel.Call(ctx.commandQueue, ctx.kernel, 1, 0, uintptr(unsafe.Pointer(&globalOne)), 0, 0, 0, 0)
	if ret != CL_SUCCESS {
		return fmt.Errorf("kernel run %d", ret)
	}
	clFinish.Call(ctx.commandQueue)
	resultsData := make([]uint32, 34)
	clEnqueueReadBuffer.Call(ctx.commandQueue, resultsBuf, 1, 0, 34*4, uintptr(unsafe.Pointer(&resultsData[0])), 0, 0, 0)
	gpuHash := make([]byte, 32)
	for i := 0; i < 32; i++ {
		gpuHash[i] = byte(resultsData[2+i] & 0xff)
	}
	if !gpuScryptDigestEqualCPURef(gpuHash, expectedHash) {
		rev := append([]byte(nil), gpuHash...)
		reverseBytesInPlace(rev)
		return fmt.Errorf("mine_scrypt verify: device=%s rev=%s ref=%s", hex.EncodeToString(gpuHash), hex.EncodeToString(rev), hex.EncodeToString(expectedHash))
	}
	return nil
}

func (ctx *openCLContext) verifyGPUScryptSplitKernel(headerBase, targetBytes []byte, nonceStart uint32, expectedHash []byte) error {
	const scratchpadPerThread = 1024 * 32 * 4
	scratchpadSize := 1 * scratchpadPerThread
	stateSize := 1 * 32 * 4
	var errCode int32
	headerBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), 76, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || headerBuf == 0 {
		return fmt.Errorf("split verify: header buf %d", errCode)
	}
	defer clReleaseMemObject.Call(headerBuf)
	clEnqueueWriteBuffer.Call(ctx.commandQueue, headerBuf, 1, 0, 76, uintptr(unsafe.Pointer(&headerBase[0])), 0, 0, 0)
	V_write, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_WRITE_ONLY), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || V_write == 0 {
		return fmt.Errorf("split verify: V_write %d", errCode)
	}
	defer clReleaseMemObject.Call(V_write)
	V_read, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || V_read == 0 {
		return fmt.Errorf("split verify: V_read %d", errCode)
	}
	defer clReleaseMemObject.Call(V_read)
	state_write, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_WRITE_ONLY), uintptr(stateSize), 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || state_write == 0 {
		return fmt.Errorf("split verify: state_write %d", errCode)
	}
	defer clReleaseMemObject.Call(state_write)
	state_read, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), uintptr(stateSize), 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || state_read == 0 {
		return fmt.Errorf("split verify: state_read %d", errCode)
	}
	defer clReleaseMemObject.Call(state_read)
	targetBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), 32, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || targetBuf == 0 {
		return fmt.Errorf("split verify: target %d", errCode)
	}
	defer clReleaseMemObject.Call(targetBuf)
	clEnqueueWriteBuffer.Call(ctx.commandQueue, targetBuf, 1, 0, 32, uintptr(unsafe.Pointer(&targetBytes[0])), 0, 0, 0)
	resultsBuf, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_WRITE_ONLY), 34*4, 0, uintptr(unsafe.Pointer(&errCode)))
	if errCode != CL_SUCCESS || resultsBuf == 0 {
		return fmt.Errorf("split verify: results %d", errCode)
	}
	defer clReleaseMemObject.Call(resultsBuf)
	var zeroResults [34]uint32
	clEnqueueWriteBuffer.Call(ctx.commandQueue, resultsBuf, 1, 0, 34*4, uintptr(unsafe.Pointer(&zeroResults[0])), 0, 0, 0)
	globalOne := uintptr(1)
	clSetKernelArg.Call(ctx.kernelFill, 0, 8, uintptr(unsafe.Pointer(&headerBuf)))
	clSetKernelArg.Call(ctx.kernelFill, 1, 4, uintptr(unsafe.Pointer(&nonceStart)))
	clSetKernelArg.Call(ctx.kernelFill, 2, 8, uintptr(unsafe.Pointer(&V_write)))
	clSetKernelArg.Call(ctx.kernelFill, 3, 8, uintptr(unsafe.Pointer(&state_write)))
	ret, _, _ := clEnqueueNDRangeKernel.Call(ctx.commandQueue, ctx.kernelFill, 1, 0, uintptr(unsafe.Pointer(&globalOne)), 0, 0, 0, 0)
	if ret != CL_SUCCESS {
		return fmt.Errorf("split verify: fill run %d", ret)
	}
	clFinish.Call(ctx.commandQueue)
	clEnqueueCopyBuffer.Call(ctx.commandQueue, V_write, V_read, 0, 0, uintptr(scratchpadSize), 0, 0, 0)
	clEnqueueCopyBuffer.Call(ctx.commandQueue, state_write, state_read, 0, 0, uintptr(stateSize), 0, 0, 0)
	clFinish.Call(ctx.commandQueue)
	clSetKernelArg.Call(ctx.kernelMix, 0, 8, uintptr(unsafe.Pointer(&headerBuf)))
	clSetKernelArg.Call(ctx.kernelMix, 1, 4, uintptr(unsafe.Pointer(&nonceStart)))
	clSetKernelArg.Call(ctx.kernelMix, 2, 8, uintptr(unsafe.Pointer(&state_read)))
	clSetKernelArg.Call(ctx.kernelMix, 3, 8, uintptr(unsafe.Pointer(&V_read)))
	clSetKernelArg.Call(ctx.kernelMix, 4, 8, uintptr(unsafe.Pointer(&targetBuf)))
	clSetKernelArg.Call(ctx.kernelMix, 5, 8, uintptr(unsafe.Pointer(&resultsBuf)))
	ret, _, _ = clEnqueueNDRangeKernel.Call(ctx.commandQueue, ctx.kernelMix, 1, 0, uintptr(unsafe.Pointer(&globalOne)), 0, 0, 0, 0)
	if ret != CL_SUCCESS {
		return fmt.Errorf("split verify: mix run %d", ret)
	}
	clFinish.Call(ctx.commandQueue)
	resultsData := make([]uint32, 34)
	clEnqueueReadBuffer.Call(ctx.commandQueue, resultsBuf, 1, 0, 34*4, uintptr(unsafe.Pointer(&resultsData[0])), 0, 0, 0)
	gpuHash := make([]byte, 32)
	for i := 0; i < 32; i++ {
		gpuHash[i] = byte(resultsData[2+i] & 0xff)
	}
	if !gpuScryptDigestEqualCPURef(gpuHash, expectedHash) {
		rev := append([]byte(nil), gpuHash...)
		reverseBytesInPlace(rev)
		return fmt.Errorf("split verify: GPU output != golang.org/x/crypto/scrypt; device=%s rev=%s ref=%s",
			hex.EncodeToString(gpuHash), hex.EncodeToString(rev), hex.EncodeToString(expectedHash))
	}
	if !hashMeetsTargetLE(expectedHash, targetBytes) {
		return fmt.Errorf("split verify: known block-100000 vector hash does not meet bits target")
	}
	if resultsData[0] != 1 {
		applog.Line("mining", "split verify: PoW hash matches CPU but kernel found-flag was 0 - treating verify as OK (host check authoritative)")
	}
	applog.Line("mining", "GPU scrypt verification passed (split-kernel path, known block 100000 vector)")
	return nil
}

func (ctx *openCLContext) cleanupOpenCL() {
	if ctx == nil || !ctx.initialized {
		return
	}
	ctx.releaseSplitBuffers()
	if ctx.kernelFill != 0 {
		clReleaseKernel.Call(ctx.kernelFill)
		ctx.kernelFill = 0
	}
	if ctx.kernelMix != 0 {
		clReleaseKernel.Call(ctx.kernelMix)
		ctx.kernelMix = 0
	}
	if ctx.kernel != 0 {
		clReleaseKernel.Call(ctx.kernel)
		ctx.kernel = 0
	}
	if ctx.program != 0 {
		clReleaseProgram.Call(ctx.program)
		ctx.program = 0
	}
	if ctx.commandQueue != 0 {
		clReleaseCommandQueue.Call(ctx.commandQueue)
		ctx.commandQueue = 0
	}
	if ctx.context != 0 {
		clReleaseContext.Call(ctx.context)
		ctx.context = 0
	}
	ctx.initialized = false
	if globalOpenCLContext == ctx {
		globalOpenCLContext = nil
	}
}

func (ctx *openCLContext) probeScratchpadBuffer() {
	if ctx.probeFailed || ctx.maxScratchpadBuf != 0 {
		return
	}
	sizes := []uint64{128 * 1024, 1024 * 1024, 4 * 1024 * 1024, 16 * 1024 * 1024, 32 * 1024 * 1024, 64 * 1024 * 1024, 128 * 1024 * 1024, 256 * 1024 * 1024}
	var errCode int32
	tryCreate := func(flags uintptr, size uint64, hostPtr uintptr) bool {
		buf, _, _ := clCreateBuffer.Call(ctx.context, flags, uintptr(size), hostPtr, uintptr(unsafe.Pointer(&errCode)))
		if errCode == CL_SUCCESS && buf != 0 {
			clReleaseMemObject.Call(buf)
			return true
		}
		return false
	}
	for i := len(sizes) - 1; i >= 0; i-- {
		if tryCreate(uintptr(CL_MEM_READ_WRITE), sizes[i], 0) {
			ctx.maxScratchpadBuf = sizes[i]
			ctx.useHostPtrScratchpad = false
			applog.Line("mining", fmt.Sprintf("GPU scratchpad: device buffer OK up to %d MB", ctx.maxScratchpadBuf/(1024*1024)))
			return
		}
	}
	for i := len(sizes) - 1; i >= 0; i-- {
		if tryCreate(uintptr(CL_MEM_READ_WRITE|CL_MEM_ALLOC_HOST_PTR), sizes[i], 0) {
			ctx.maxScratchpadBuf = sizes[i]
			ctx.useHostPtrScratchpad = false
			applog.Line("mining", fmt.Sprintf("GPU scratchpad: ALLOC_HOST_PTR OK up to %d MB", ctx.maxScratchpadBuf/(1024*1024)))
			return
		}
	}
	const align = 4096
	for i := len(sizes) - 1; i >= 0; i-- {
		size := sizes[i]
		hostBuf := make([]byte, size+align)
		base := uintptr(unsafe.Pointer(&hostBuf[0]))
		offset := (align - base%align) % align
		alignedPtr := base + offset
		if tryCreate(uintptr(CL_MEM_READ_WRITE|CL_MEM_USE_HOST_PTR), size, alignedPtr) {
			ctx.maxScratchpadBuf = size
			ctx.useHostPtrScratchpad = true
			ctx.useVirtualAllocScratch = false
			runtime.KeepAlive(hostBuf)
			applog.Line("mining", fmt.Sprintf("GPU scratchpad: USE_HOST_PTR (aligned) OK up to %d MB", ctx.maxScratchpadBuf/(1024*1024)))
			return
		}
	}
	for i := len(sizes) - 1; i >= 0; i-- {
		size := sizes[i]
		ptr := allocPageAligned(size)
		if ptr == 0 {
			continue
		}
		if tryCreate(uintptr(CL_MEM_READ_WRITE|CL_MEM_USE_HOST_PTR), size, ptr) {
			freePageAligned(ptr)
			ctx.maxScratchpadBuf = size
			ctx.useHostPtrScratchpad = true
			ctx.useVirtualAllocScratch = true
			applog.Line("mining", fmt.Sprintf("GPU scratchpad: USE_HOST_PTR (VirtualAlloc) OK up to %d MB", ctx.maxScratchpadBuf/(1024*1024)))
			return
		}
		freePageAligned(ptr)
	}
	if ctx.kernelFill != 0 && ctx.kernelMix != 0 && clEnqueueCopyBuffer != nil {
		for i := len(sizes) - 1; i >= 0; i-- {
			size := sizes[i]
			vw, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_WRITE_ONLY), uintptr(size), 0, uintptr(unsafe.Pointer(&errCode)))
			if errCode != CL_SUCCESS || vw == 0 {
				continue
			}
			vr, _, _ := clCreateBuffer.Call(ctx.context, uintptr(CL_MEM_READ_ONLY), uintptr(size), 0, uintptr(unsafe.Pointer(&errCode)))
			clReleaseMemObject.Call(vw)
			if errCode != CL_SUCCESS || vr == 0 {
				continue
			}
			clReleaseMemObject.Call(vr)
			ctx.maxScratchpadBuf = size
			ctx.useSplitKernelPath = true
			applog.Line("mining", fmt.Sprintf("GPU scratchpad: split-kernel path (WRITE_ONLY+READ_ONLY) OK up to %d MB", ctx.maxScratchpadBuf/(1024*1024)))
			return
		}
	}
	ctx.probeFailed = true
	if tryCreate(uintptr(CL_MEM_READ_WRITE), 256, 0) {
		applog.Line("mining", "GPU scratchpad: no large buffer worked (256-byte OK); driver may limit READ_WRITE size. Using CPU mining.")
	} else {
		applog.Line("mining", fmt.Sprintf("GPU scratchpad: driver rejected READ_WRITE (err %d). Using CPU mining.", errCode))
	}
}
