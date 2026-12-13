// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package mining

import (
	"context"
	"testing"
)

// Every search round must run on the same device buffer set. Allocating a new
// set per round is what grew a node by about half a gigabyte per round on an
// Intel UHD 600. Needs a real OpenCL GPU; skipped where there is none.
func TestOpenCLRoundsReuseOneBufferSet(t *testing.T) {
	if testing.Short() {
		t.Skip("OpenCL init is slow")
	}
	InitGPU()
	h, ok := gpuBackend.(*openclHasher)
	if !gpuReady || !ok || h == nil {
		t.Skip("no usable OpenCL GPU on this machine")
	}
	// Test-only header: all zeroes. The hardest compact target cannot be hit,
	// so each round runs its whole budget.
	header := make([]byte, 76)
	const bits = 0x03000001
	if _, found, n := h.Mine(context.Background(), header, bits, 512); found || n == 0 {
		t.Fatalf("first round: found=%v hashes=%d", found, n)
	}
	if !h.ctx.useSplitKernelPath {
		t.Skip("this device uses the single-kernel path")
	}
	first := h.ctx.split
	if first.header == 0 || first.vWrite == 0 || first.vRead == 0 || first.threads == 0 {
		t.Fatalf("split path ran without a hasher-owned buffer set: %+v", first)
	}
	for i := 0; i < 3; i++ {
		header[0] = byte(i + 1)
		// A smaller round must fit in the existing set too.
		if _, _, n := h.Mine(context.Background(), header, bits, 256); n == 0 {
			t.Fatalf("round %d hashed nothing", i+2)
		}
		if h.ctx.split != first {
			t.Fatalf("round %d replaced the buffer set: %+v then %+v", i+2, first, h.ctx.split)
		}
	}
}

// Two rounds must not share kernel arguments. The second caller gets nothing
// from the GPU and Search continues on CPU.
func TestOpenCLMineRefusesConcurrentRound(t *testing.T) {
	h := &openclHasher{ctx: &openCLContext{initialized: true, useSplitKernelPath: true}}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, found, n := h.Mine(context.Background(), make([]byte, 76), 0x1e0ffff0, 256); found || n != 0 {
		t.Fatalf("concurrent round ran: found=%v hashes=%d", found, n)
	}
}
