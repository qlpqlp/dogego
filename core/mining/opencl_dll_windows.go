// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package mining

import (
	"fmt"
	"sync"
	"syscall"
)

var (
	openclDLL                 *syscall.DLL
	clGetPlatformIDs          *syscall.Proc
	clGetDeviceIDs            *syscall.Proc
	clCreateContext           *syscall.Proc
	clCreateCommandQueue      *syscall.Proc
	clGetDeviceInfo           *syscall.Proc
	clReleaseContext          *syscall.Proc
	clReleaseCommandQueue     *syscall.Proc
	clCreateProgramWithSource *syscall.Proc
	clBuildProgram            *syscall.Proc
	clGetProgramBuildInfo     *syscall.Proc
	clCreateKernel            *syscall.Proc
	clCreateBuffer            *syscall.Proc
	clEnqueueWriteBuffer      *syscall.Proc
	clEnqueueReadBuffer       *syscall.Proc
	clEnqueueCopyBuffer       *syscall.Proc
	clSetKernelArg            *syscall.Proc
	clEnqueueNDRangeKernel    *syscall.Proc
	clFinish                  *syscall.Proc
	clReleaseProgram          *syscall.Proc
	clReleaseKernel           *syscall.Proc
	clReleaseMemObject        *syscall.Proc
	openclInitialized         bool
	openclInitMutex           sync.Mutex
)

const (
	CL_SUCCESS                   = 0
	CL_DEVICE_TYPE_GPU           = 0x00000004
	CL_DEVICE_TYPE_CPU           = 0x00000002
	CL_DEVICE_NAME               = 0x102B
	CL_DEVICE_GLOBAL_MEM_SIZE    = 0x101F
	CL_DEVICE_MAX_MEM_ALLOC_SIZE = 0x1010
	CL_MEM_READ_ONLY             = 0x1
	CL_MEM_WRITE_ONLY            = 0x2
	CL_MEM_READ_WRITE            = 0x3
	CL_MEM_ALLOC_HOST_PTR        = 0x20
	CL_MEM_USE_HOST_PTR          = 0x40
	CL_PROGRAM_BUILD_LOG         = 0x1183
	CL_PROGRAM_BUILD_STATUS      = 0x1181
	CL_BUILD_SUCCESS             = 0
	CL_INVALID_KERNEL_NAME       = -46
	CL_INVALID_VALUE             = -30
)

var (
	winVirtualAlloc *syscall.Proc
	winVirtualFree  *syscall.Proc
)

const (
	winMEM_COMMIT     = 0x1000
	winMEM_RESERVE    = 0x2000
	winMEM_RELEASE    = 0x8000
	winPAGE_READWRITE = 0x04
	winPAGE_SIZE      = 4096
)

func initWinAlloc() {
	if winVirtualAlloc != nil {
		return
	}
	dll, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		return
	}
	winVirtualAlloc, _ = dll.FindProc("VirtualAlloc")
	winVirtualFree, _ = dll.FindProc("VirtualFree")
}

func allocPageAligned(size uint64) uintptr {
	initWinAlloc()
	if winVirtualAlloc == nil {
		return 0
	}
	allocSize := (size + winPAGE_SIZE - 1) / winPAGE_SIZE * winPAGE_SIZE
	ptr, _, _ := winVirtualAlloc.Call(0, uintptr(allocSize), winMEM_COMMIT|winMEM_RESERVE, winPAGE_READWRITE)
	return ptr
}

func freePageAligned(ptr uintptr) {
	if ptr == 0 || winVirtualFree == nil {
		return
	}
	winVirtualFree.Call(ptr, 0, winMEM_RELEASE)
}

func initOpenCLDLL() error {
	openclInitMutex.Lock()
	defer openclInitMutex.Unlock()
	if openclInitialized {
		return nil
	}
	dll, err := syscall.LoadDLL("OpenCL.dll")
	if err != nil {
		return fmt.Errorf("failed to load OpenCL.dll: %v (GPU drivers may not be installed)", err)
	}
	openclDLL = dll
	clGetPlatformIDs, _ = dll.FindProc("clGetPlatformIDs")
	clGetDeviceIDs, _ = dll.FindProc("clGetDeviceIDs")
	clCreateContext, _ = dll.FindProc("clCreateContext")
	clCreateCommandQueue, _ = dll.FindProc("clCreateCommandQueue")
	clGetDeviceInfo, _ = dll.FindProc("clGetDeviceInfo")
	clReleaseContext, _ = dll.FindProc("clReleaseContext")
	clReleaseCommandQueue, _ = dll.FindProc("clReleaseCommandQueue")
	clCreateProgramWithSource, _ = dll.FindProc("clCreateProgramWithSource")
	clBuildProgram, _ = dll.FindProc("clBuildProgram")
	clGetProgramBuildInfo, _ = dll.FindProc("clGetProgramBuildInfo")
	clCreateKernel, _ = dll.FindProc("clCreateKernel")
	clCreateBuffer, _ = dll.FindProc("clCreateBuffer")
	clEnqueueWriteBuffer, _ = dll.FindProc("clEnqueueWriteBuffer")
	clEnqueueReadBuffer, _ = dll.FindProc("clEnqueueReadBuffer")
	clEnqueueCopyBuffer, _ = dll.FindProc("clEnqueueCopyBuffer")
	clSetKernelArg, _ = dll.FindProc("clSetKernelArg")
	clEnqueueNDRangeKernel, _ = dll.FindProc("clEnqueueNDRangeKernel")
	clFinish, _ = dll.FindProc("clFinish")
	clReleaseProgram, _ = dll.FindProc("clReleaseProgram")
	clReleaseKernel, _ = dll.FindProc("clReleaseKernel")
	clReleaseMemObject, _ = dll.FindProc("clReleaseMemObject")
	if clGetPlatformIDs == nil || clGetDeviceIDs == nil {
		return fmt.Errorf("failed to find OpenCL functions in OpenCL.dll")
	}
	openclInitialized = true
	return nil
}
