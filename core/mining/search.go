// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

// Package mining provides in-process Dogecoin scrypt nonce search (CPU and optional GPU).
package mining

import (
	"context"
	"encoding/binary"
	"runtime"
	"sync"
	"sync/atomic"

	"dogego/consensus"
	"dogego/pow"
)

// DeviceInfo describes the active hasher.
type DeviceInfo struct {
	Backend string // "cpu" | "opencl" | "cuda"
	Name    string
}

var (
	gpuOnce  sync.Once
	gpuReady bool
	gpuInfo  DeviceInfo
	gpuBackend hasher
)

// hasher is a nonce search backend. Mine must call NoteHashes for every batch it
// completes while running: one search round lasts until a template change or the full
// nonce range, and a rate reported only at the end read as 0 H/s ("waiting") on the
// dashboard the whole time the miner was busy.
type hasher interface {
	Mine(ctx context.Context, header76 []byte, bits uint32, maxTries uint64) (nonce uint32, ok bool, hashes uint64)
	Info() DeviceInfo
}

// cpuHashFlushEvery is how many scrypt hashes a CPU worker attempts between NoteHashes
// calls (a few dozen milliseconds per core).
const cpuHashFlushEvery = 32

// InitGPU probes OpenCL (and CUDA when built) once. Safe to call repeatedly.
func InitGPU() DeviceInfo {
	gpuOnce.Do(func() {
		if h, info, ok := tryInitGPU(); ok {
			gpuBackend = h
			gpuInfo = info
			gpuReady = true
		}
	})
	if gpuReady {
		return gpuInfo
	}
	return DeviceInfo{Backend: "cpu", Name: "CPU"}
}

// GPUAvailable reports whether an in-process GPU scrypt backend initialized.
func GPUAvailable() bool {
	InitGPU()
	return gpuReady
}

// Search finds a nonce for a 76-byte header prefix (nonce written in bytes 76..79 of the full header).
// When preferGPU and a GPU backend is ready, uses GPU; otherwise multi-core CPU.
func Search(ctx context.Context, header76 []byte, bits uint32, preferGPU bool, maxTries uint64) (nonce uint32, ok bool, info DeviceInfo) {
	if len(header76) != 76 {
		return 0, false, DeviceInfo{Backend: "cpu", Name: "invalid header"}
	}
	if maxTries == 0 {
		maxTries = 1 << 32
	}
	if preferGPU {
		InitGPU()
	}
	if preferGPU && gpuReady && gpuBackend != nil {
		// Hashers report progress through NoteHashes per batch while mining.
		n, found, _ := gpuBackend.Mine(ctx, header76, bits, maxTries)
		info = gpuInfo
		if found {
			return n, true, info
		}
		if ctx.Err() != nil {
			return 0, false, info
		}
	}
	n, found := searchCPU(ctx, header76, bits, maxTries)
	return n, found, DeviceInfo{Backend: "cpu", Name: "CPU"}
}

func searchCPU(ctx context.Context, header76 []byte, bits uint32, maxTries uint64) (uint32, bool) {
	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}
	if uint64(workers) > maxTries && maxTries > 0 {
		workers = int(maxTries)
	}
	var (
		foundNonce uint32
		foundOK    atomic.Bool
		next       atomic.Uint64
	)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var h80 [80]byte
			copy(h80[:76], header76)
			var pending uint64
			defer func() { NoteHashes(pending) }()
			for {
				if foundOK.Load() || ctx.Err() != nil {
					return
				}
				i := next.Add(1) - 1
				if i >= maxTries {
					return
				}
				nonce := uint32(i)
				binary.LittleEndian.PutUint32(h80[76:80], nonce)
				ph := pow.ScryptHashLE(h80[:])
				pending++
				if pending >= cpuHashFlushEvery {
					NoteHashes(pending)
					pending = 0
				}
				if pow.CheckProofOfWorkLE(ph[:], bits, consensus.PowLimitHex) == nil {
					if foundOK.CompareAndSwap(false, true) {
						foundNonce = nonce
					}
					return
				}
			}
		}()
	}
	wg.Wait()
	return foundNonce, foundOK.Load()
}
