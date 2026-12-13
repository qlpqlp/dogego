// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package mining

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"dogego/applog"
	"golang.org/x/crypto/scrypt"
)

type openclHasher struct {
	ctx *openCLContext
	// mu serializes search rounds: the kernels and the shared buffer set hold
	// one round's arguments at a time.
	mu sync.Mutex
}

// splitBuffers is the device memory one split-kernel search round needs: two
// scratchpads (one per kernel) plus small header, target, result and state buffers.
type splitBuffers struct {
	header, target, results uintptr
	vWrite, vRead           uintptr
	stateWrite, stateRead   uintptr
	threads                 uint64
}

// ensureSplitBuffers returns true when ctx.split can serve a round of the given
// thread count, creating the set on first use.
//
// The set lives as long as the hasher. Each round used to create and release its
// own two scratchpads (512 MB at 2048 threads). On an Intel UHD 600 the process
// grew by about that much every round and never shrank: six rounds took a testnet
// node from 0.67 GiB to 3.45 GiB. An integrated GPU uses host RAM, so that growth
// landed on the machine and the page file. One set, reused, cannot grow per round.
func (ctx *openCLContext) ensureSplitBuffers(threads uint64, headerLen int) bool {
	if threads == 0 || headerLen <= 0 {
		return false
	}
	if ctx.split.header != 0 && ctx.split.threads >= threads {
		return true
	}
	ctx.releaseSplitBuffers()
	const scratchpadPerThread = 1024 * 32 * 4
	scratchpadSize := threads * scratchpadPerThread
	stateSize := threads * 32 * 4
	var b splitBuffers
	var errCode int32
	create := func(flags uintptr, size uint64) uintptr {
		if errCode != CL_SUCCESS {
			return 0
		}
		buf, _, _ := clCreateBuffer.Call(ctx.context, flags, uintptr(size), 0, uintptr(unsafe.Pointer(&errCode)))
		if errCode == CL_SUCCESS && buf == 0 {
			errCode = -1
		}
		return buf
	}
	b.header = create(uintptr(CL_MEM_READ_ONLY), uint64(headerLen))
	b.target = create(uintptr(CL_MEM_READ_ONLY), 32)
	b.results = create(uintptr(CL_MEM_WRITE_ONLY), 34*4)
	b.vWrite = create(uintptr(CL_MEM_WRITE_ONLY), scratchpadSize)
	b.vRead = create(uintptr(CL_MEM_READ_ONLY), scratchpadSize)
	b.stateWrite = create(uintptr(CL_MEM_WRITE_ONLY), stateSize)
	b.stateRead = create(uintptr(CL_MEM_READ_ONLY), stateSize)
	if errCode != CL_SUCCESS {
		releaseMem(b.header, b.target, b.results, b.vWrite, b.vRead, b.stateWrite, b.stateRead)
		return false
	}
	b.threads = threads
	ctx.split = b
	applog.Line("mining", fmt.Sprintf("GPU work buffers allocated once: %d threads, %d MB, reused by every search round",
		threads, (2*scratchpadSize+2*stateSize)/(1024*1024)))
	return true
}

func (ctx *openCLContext) releaseSplitBuffers() {
	b := ctx.split
	ctx.split = splitBuffers{}
	releaseMem(b.header, b.target, b.results, b.vWrite, b.vRead, b.stateWrite, b.stateRead)
}

func (h *openclHasher) Info() DeviceInfo {
	name := "OpenCL GPU"
	if h.ctx != nil && h.ctx.deviceName != "" {
		name = h.ctx.deviceName
	}
	return DeviceInfo{Backend: "opencl", Name: name}
}

func (h *openclHasher) Mine(ctx context.Context, header76 []byte, bits uint32, maxTries uint64) (uint32, bool, uint64) {
	if h == nil || h.ctx == nil || !h.ctx.initialized || h.ctx.scryptVerifyFailed {
		return 0, false, 0
	}
	if len(header76) != 76 {
		return 0, false, 0
	}
	if h.ctx.kernel == 0 && !h.ctx.useSplitKernelPath {
		return 0, false, 0
	}
	// A second caller while a round is running falls back to CPU in Search
	// instead of sharing kernel arguments and buffers with the first.
	if !h.mu.TryLock() {
		return 0, false, 0
	}
	defer h.mu.Unlock()
	ocl := h.ctx
	ocl.probeScratchpadBuffer()
	if ocl.maxScratchpadBuf == 0 {
		return 0, false, 0
	}

	headerBase := make([]byte, 76)
	copy(headerBase, header76)
	targetBytes := targetBytesLE(bits)

	const scratchpadPerThread = 1024 * 32 * 4
	const maxThreadsPerBatch = 8192
	var globalMem uint64
	clGetDeviceInfo.Call(ocl.device, CL_DEVICE_GLOBAL_MEM_SIZE, 8, uintptr(unsafe.Pointer(&globalMem)), 0)
	var maxAllocSize uint64
	clGetDeviceInfo.Call(ocl.device, CL_DEVICE_MAX_MEM_ALLOC_SIZE, 8, uintptr(unsafe.Pointer(&maxAllocSize)), 0)

	maxByVRAM := uint64(0)
	if globalMem > scratchpadPerThread {
		maxByVRAM = (globalMem / 4) / scratchpadPerThread
		if maxByVRAM > 256 {
			maxByVRAM = (maxByVRAM / 256) * 256
		}
	}
	maxByAlloc := uint64(0)
	if maxAllocSize > scratchpadPerThread {
		maxByAlloc = maxAllocSize / scratchpadPerThread
		if maxByAlloc > 256 {
			maxByAlloc = (maxByAlloc / 256) * 256
		}
	}
	batchSize := uint64(maxThreadsPerBatch)
	if maxByVRAM > 0 && batchSize > maxByVRAM {
		batchSize = maxByVRAM
	}
	if maxByAlloc > 0 && batchSize > maxByAlloc {
		batchSize = maxByAlloc
		if batchSize < 256 {
			batchSize = 256
		}
	}
	if ocl.maxScratchpadBuf > 0 && (batchSize*scratchpadPerThread) > ocl.maxScratchpadBuf {
		batchSize = ocl.maxScratchpadBuf / scratchpadPerThread
		if batchSize > 256 {
			batchSize = (batchSize / 256) * 256
		}
		if batchSize < 256 {
			batchSize = 256
		}
	}
	if batchSize > maxTries {
		batchSize = maxTries
	}
	if batchSize > 256 {
		batchSize = (batchSize / 256) * 256
	}
	if batchSize == 0 {
		batchSize = 256
		if batchSize > maxTries {
			batchSize = maxTries
		}
	}
	if batchSize == 0 {
		return 0, false, 0
	}
	if !ocl.loggedBatchOnce {
		scratchpadMB := (batchSize * scratchpadPerThread) / (1024 * 1024)
		applog.Line("mining", fmt.Sprintf("GPU batch: %d threads, scratchpad %d MB (max single alloc %d MB)", batchSize, scratchpadMB, maxAllocSize/(1024*1024)))
		ocl.loggedBatchOnce = true
	}

	var reuseHeaderBuf, reuseTargetBuf, reuseResultsBuf, reuseV_write, reuseV_read, reuseState_write, reuseState_read uintptr
	if ocl.useSplitKernelPath && ocl.kernelFill != 0 && ocl.kernelMix != 0 && clEnqueueCopyBuffer != nil {
		// The buffer set belongs to the hasher, not to this round. If it cannot be
		// created the loop below falls back to per-batch buffers as before.
		if ocl.ensureSplitBuffers(batchSize, len(headerBase)) {
			b := ocl.split
			reuseHeaderBuf, reuseTargetBuf, reuseResultsBuf = b.header, b.target, b.results
			reuseV_write, reuseV_read = b.vWrite, b.vRead
			reuseState_write, reuseState_read = b.stateWrite, b.stateRead
			clEnqueueWriteBuffer.Call(ocl.commandQueue, reuseHeaderBuf, 1, 0, uintptr(len(headerBase)), uintptr(unsafe.Pointer(&headerBase[0])), 0, 0, 0)
			clEnqueueWriteBuffer.Call(ocl.commandQueue, reuseTargetBuf, 1, 0, 32, uintptr(unsafe.Pointer(&targetBytes[0])), 0, 0, 0)
		}
	}

	startNonce := uint32(0)
	totalHashesAttempted := uint64(0)

	for totalHashesAttempted < maxTries {
		if ctx.Err() != nil {
			return 0, false, totalHashesAttempted
		}

		var hostScratchpad []byte
		var hostScratchpadPtr uintptr
		remainingHashes := maxTries - totalHashesAttempted
		workSize := batchSize
		if remainingHashes < batchSize {
			workSize = remainingHashes
		}
		if workSize > 256 {
			workSize = (workSize / 256) * 256
		} else if workSize > 0 && workSize < 256 {
			if workSize > 128 {
				workSize = 128
			} else if workSize > 64 {
				workSize = 64
			} else {
				workSize = 32
				if remainingHashes < 32 {
					workSize = remainingHashes
				}
			}
		}
		if workSize == 0 {
			break
		}

		nonceStart := startNonce + uint32(totalHashesAttempted)
		var errCode int32
		var ret uintptr
		var headerBaseBuf, targetBuf, resultsBuf uintptr
		usingReuseBuffers := ocl.useSplitKernelPath && reuseHeaderBuf != 0

		if !usingReuseBuffers {
			headerBaseBuf, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_READ_ONLY), uintptr(len(headerBase)), 0, uintptr(unsafe.Pointer(&errCode)))
			if errCode != CL_SUCCESS || headerBaseBuf == 0 {
				totalHashesAttempted += workSize
				continue
			}
			ret, _, _ = clEnqueueWriteBuffer.Call(ocl.commandQueue, headerBaseBuf, 1, 0, uintptr(len(headerBase)), uintptr(unsafe.Pointer(&headerBase[0])), 0, 0, 0)
			if ret != CL_SUCCESS {
				clReleaseMemObject.Call(headerBaseBuf)
				totalHashesAttempted += workSize
				continue
			}
			targetBuf, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_READ_ONLY), 32, 0, uintptr(unsafe.Pointer(&errCode)))
			if errCode != CL_SUCCESS || targetBuf == 0 {
				clReleaseMemObject.Call(headerBaseBuf)
				totalHashesAttempted += workSize
				continue
			}
			ret, _, _ = clEnqueueWriteBuffer.Call(ocl.commandQueue, targetBuf, 1, 0, 32, uintptr(unsafe.Pointer(&targetBytes[0])), 0, 0, 0)
			if ret != CL_SUCCESS {
				clReleaseMemObject.Call(headerBaseBuf)
				clReleaseMemObject.Call(targetBuf)
				totalHashesAttempted += workSize
				continue
			}
			resultsBuf, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_WRITE_ONLY), 34*4, 0, uintptr(unsafe.Pointer(&errCode)))
			if errCode != CL_SUCCESS || resultsBuf == 0 {
				clReleaseMemObject.Call(headerBaseBuf)
				clReleaseMemObject.Call(targetBuf)
				totalHashesAttempted += workSize
				continue
			}
		} else {
			headerBaseBuf = reuseHeaderBuf
			targetBuf = reuseTargetBuf
			resultsBuf = reuseResultsBuf
		}

		var zeroResults [34]uint32
		clEnqueueWriteBuffer.Call(ocl.commandQueue, resultsBuf, 1, 0, 34*4, uintptr(unsafe.Pointer(&zeroResults[0])), 0, 0, 0)

		if ocl.useSplitKernelPath && ocl.kernelFill != 0 && ocl.kernelMix != 0 && clEnqueueCopyBuffer != nil {
			scratchpadSize := workSize * scratchpadPerThread
			stateSize := workSize * 32 * 4
			V_write := reuseV_write
			V_read := reuseV_read
			state_write := reuseState_write
			state_read := reuseState_read
			if !usingReuseBuffers {
				V_write, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_WRITE_ONLY), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
				if errCode != CL_SUCCESS || V_write == 0 {
					releaseMem(headerBaseBuf, targetBuf, resultsBuf)
					totalHashesAttempted += workSize
					continue
				}
				V_read, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_READ_ONLY), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
				if errCode != CL_SUCCESS || V_read == 0 {
					releaseMem(headerBaseBuf, targetBuf, resultsBuf, V_write)
					totalHashesAttempted += workSize
					continue
				}
				state_write, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_WRITE_ONLY), uintptr(stateSize), 0, uintptr(unsafe.Pointer(&errCode)))
				if errCode != CL_SUCCESS || state_write == 0 {
					releaseMem(headerBaseBuf, targetBuf, resultsBuf, V_write, V_read)
					totalHashesAttempted += workSize
					continue
				}
				state_read, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_READ_ONLY), uintptr(stateSize), 0, uintptr(unsafe.Pointer(&errCode)))
				if errCode != CL_SUCCESS || state_read == 0 {
					releaseMem(headerBaseBuf, targetBuf, resultsBuf, V_write, V_read, state_write)
					totalHashesAttempted += workSize
					continue
				}
			}

			globalWorkSize := uintptr(workSize)
			var localWorkSize uintptr
			localWorkSizePtr := pickLocalWorkSize(workSize, &localWorkSize)
			clSetKernelArg.Call(ocl.kernelFill, 0, 8, uintptr(unsafe.Pointer(&headerBaseBuf)))
			clSetKernelArg.Call(ocl.kernelFill, 1, 4, uintptr(unsafe.Pointer(&nonceStart)))
			clSetKernelArg.Call(ocl.kernelFill, 2, 8, uintptr(unsafe.Pointer(&V_write)))
			clSetKernelArg.Call(ocl.kernelFill, 3, 8, uintptr(unsafe.Pointer(&state_write)))
			ret, _, _ = clEnqueueNDRangeKernel.Call(ocl.commandQueue, ocl.kernelFill, 1, 0, uintptr(unsafe.Pointer(&globalWorkSize)), localWorkSizePtr, 0, 0, 0)
			if ret != CL_SUCCESS {
				if !usingReuseBuffers {
					releaseMem(headerBaseBuf, targetBuf, resultsBuf, V_write, V_read, state_write, state_read)
				}
				totalHashesAttempted += workSize
				continue
			}
			clEnqueueCopyBuffer.Call(ocl.commandQueue, V_write, V_read, 0, 0, uintptr(scratchpadSize), 0, 0, 0)
			clEnqueueCopyBuffer.Call(ocl.commandQueue, state_write, state_read, 0, 0, uintptr(stateSize), 0, 0, 0)
			clFinish.Call(ocl.commandQueue)
			clSetKernelArg.Call(ocl.kernelMix, 0, 8, uintptr(unsafe.Pointer(&headerBaseBuf)))
			clSetKernelArg.Call(ocl.kernelMix, 1, 4, uintptr(unsafe.Pointer(&nonceStart)))
			clSetKernelArg.Call(ocl.kernelMix, 2, 8, uintptr(unsafe.Pointer(&state_read)))
			clSetKernelArg.Call(ocl.kernelMix, 3, 8, uintptr(unsafe.Pointer(&V_read)))
			clSetKernelArg.Call(ocl.kernelMix, 4, 8, uintptr(unsafe.Pointer(&targetBuf)))
			clSetKernelArg.Call(ocl.kernelMix, 5, 8, uintptr(unsafe.Pointer(&resultsBuf)))
			ret, _, _ = clEnqueueNDRangeKernel.Call(ocl.commandQueue, ocl.kernelMix, 1, 0, uintptr(unsafe.Pointer(&globalWorkSize)), localWorkSizePtr, 0, 0, 0)
			if ret != CL_SUCCESS {
				if !usingReuseBuffers {
					releaseMem(headerBaseBuf, targetBuf, resultsBuf, V_write, V_read, state_write, state_read)
				}
				totalHashesAttempted += workSize
				continue
			}
			clFinish.Call(ocl.commandQueue)
			resultsData := make([]uint32, 34)
			ret, _, _ = clEnqueueReadBuffer.Call(ocl.commandQueue, resultsBuf, 1, 0, uintptr(34*4), uintptr(unsafe.Pointer(&resultsData[0])), 0, 0, 0)
			if !usingReuseBuffers {
				releaseMem(headerBaseBuf, targetBuf, resultsBuf, V_write, V_read, state_write, state_read)
			}
			batchFound, batchNonce := verifyGPUHit(resultsData, ret == CL_SUCCESS, headerBase, targetBytes)
			totalHashesAttempted += workSize
			NoteHashes(workSize)
			if batchFound {
				return batchNonce, true, totalHashesAttempted
			}
			continue
		}

		// Single-kernel mine_scrypt path
		scratchpadSize := workSize * scratchpadPerThread
		var scratchpadBuf uintptr
		if ocl.useHostPtrScratchpad {
			var hostPtr uintptr
			if ocl.useVirtualAllocScratch {
				hostScratchpadPtr = allocPageAligned(scratchpadSize)
				if hostScratchpadPtr == 0 {
					releaseMem(headerBaseBuf, targetBuf, resultsBuf)
					totalHashesAttempted += workSize
					continue
				}
				hostPtr = hostScratchpadPtr
			} else {
				const align = 4096
				hostScratchpad = make([]byte, scratchpadSize+align)
				base := uintptr(unsafe.Pointer(&hostScratchpad[0]))
				offset := (align - base%align) % align
				hostPtr = base + offset
			}
			scratchpadBuf, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_READ_WRITE|CL_MEM_USE_HOST_PTR), uintptr(scratchpadSize), hostPtr, uintptr(unsafe.Pointer(&errCode)))
		} else {
			scratchpadBuf, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_READ_WRITE), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
			if errCode != CL_SUCCESS || scratchpadBuf == 0 {
				scratchpadBuf, _, _ = clCreateBuffer.Call(ocl.context, uintptr(CL_MEM_READ_WRITE|CL_MEM_ALLOC_HOST_PTR), uintptr(scratchpadSize), 0, uintptr(unsafe.Pointer(&errCode)))
			}
		}
		if errCode != CL_SUCCESS || scratchpadBuf == 0 {
			releaseMem(headerBaseBuf, targetBuf, resultsBuf)
			if errCode == CL_INVALID_VALUE && batchSize > 256 {
				batchSize = batchSize / 2
				if batchSize < 256 {
					batchSize = 256
				}
				applog.Line("mining", fmt.Sprintf("Reducing GPU batch to %d threads (%d MB scratchpad), retrying...", batchSize, (batchSize*scratchpadPerThread)/(1024*1024)))
			} else {
				totalHashesAttempted += workSize
			}
			continue
		}

		clSetKernelArg.Call(ocl.kernel, 0, 8, uintptr(unsafe.Pointer(&headerBaseBuf)))
		clSetKernelArg.Call(ocl.kernel, 1, 4, uintptr(unsafe.Pointer(&nonceStart)))
		clSetKernelArg.Call(ocl.kernel, 2, 8, uintptr(unsafe.Pointer(&targetBuf)))
		clSetKernelArg.Call(ocl.kernel, 3, 8, uintptr(unsafe.Pointer(&resultsBuf)))
		clSetKernelArg.Call(ocl.kernel, 4, 8, uintptr(unsafe.Pointer(&scratchpadBuf)))

		globalWorkSize := uintptr(workSize)
		var localWorkSize uintptr
		localWorkSizePtr := pickLocalWorkSize(workSize, &localWorkSize)
		ret, _, _ = clEnqueueNDRangeKernel.Call(ocl.commandQueue, ocl.kernel, 1, 0, uintptr(unsafe.Pointer(&globalWorkSize)), localWorkSizePtr, 0, 0, 0)
		if ret != CL_SUCCESS {
			releaseMem(headerBaseBuf, targetBuf, resultsBuf)
			runtime.KeepAlive(hostScratchpad)
			clReleaseMemObject.Call(scratchpadBuf)
			if ocl.useVirtualAllocScratch && hostScratchpadPtr != 0 {
				freePageAligned(hostScratchpadPtr)
			}
			totalHashesAttempted += workSize
			continue
		}
		clFinish.Call(ocl.commandQueue)

		resultsData := make([]uint32, 34)
		ret, _, _ = clEnqueueReadBuffer.Call(ocl.commandQueue, resultsBuf, 1, 0, uintptr(34*4), uintptr(unsafe.Pointer(&resultsData[0])), 0, 0, 0)
		releaseMem(headerBaseBuf, targetBuf, resultsBuf)
		runtime.KeepAlive(hostScratchpad)
		clReleaseMemObject.Call(scratchpadBuf)
		if ocl.useVirtualAllocScratch && hostScratchpadPtr != 0 {
			freePageAligned(hostScratchpadPtr)
		}
		if ret != CL_SUCCESS {
			totalHashesAttempted += workSize
			continue
		}
		batchFound, batchNonce := verifyGPUHit(resultsData, true, headerBase, targetBytes)
		totalHashesAttempted += workSize
		NoteHashes(workSize)
		if batchFound {
			return batchNonce, true, totalHashesAttempted
		}
	}
	return 0, false, totalHashesAttempted
}

func releaseMem(bufs ...uintptr) {
	for _, b := range bufs {
		if b != 0 {
			clReleaseMemObject.Call(b)
		}
	}
}

// pickLocalWorkSize writes a divisor into *out (caller-owned) and returns a pointer for clEnqueueNDRangeKernel, or 0 to let the driver choose.
func pickLocalWorkSize(workSize uint64, out *uintptr) uintptr {
	*out = 0
	for _, size := range []uintptr{128, 64, 256, 32, 16} {
		if workSize%uint64(size) == 0 {
			*out = size
			return uintptr(unsafe.Pointer(out))
		}
	}
	return 0
}

func verifyGPUHit(resultsData []uint32, readOK bool, headerBase, targetBytes []byte) (bool, uint32) {
	if !readOK || len(resultsData) < 34 || resultsData[0] != 1 {
		return false, 0
	}
	batchNonce := resultsData[1]
	batchHash := make([]byte, 32)
	for i := 0; i < 32; i++ {
		batchHash[i] = byte(resultsData[2+i] & 0xff)
	}
	lePow, okLE := scryptPowDigestPickLE(batchHash, targetBytes)
	if !okLE {
		applog.Line("mining", "GPU reported block but host verification failed (hash > target) - ignoring")
		return false, 0
	}
	_ = lePow
	header80 := make([]byte, 80)
	copy(header80[:76], headerBase)
	binary.LittleEndian.PutUint32(header80[76:], batchNonce)
	cpuHash, cpuErr := scrypt.Key(header80, header80, 1024, 1, 1, 32)
	if cpuErr != nil {
		applog.Line("mining", fmt.Sprintf("CPU Scrypt verification error for nonce %d: %v - discarding GPU result", batchNonce, cpuErr))
		return false, 0
	}
	if !hashMeetsTargetLE(cpuHash, targetBytes) {
		applog.Line("mining", fmt.Sprintf("GPU false positive: CPU Scrypt hash does not meet target for nonce %d - discarding", batchNonce))
		return false, 0
	}
	applog.Line("mining", fmt.Sprintf("GPU found block! Nonce: %d (CPU Scrypt verified)", batchNonce))
	return true, batchNonce
}
