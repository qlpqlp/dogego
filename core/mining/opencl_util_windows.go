// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package mining

import (
	"bytes"

	"dogego/pow"
)

func reverseBytesInPlace(b []byte) {
	for i := 0; i < len(b)/2; i++ {
		j := len(b) - 1 - i
		b[i], b[j] = b[j], b[i]
	}
}

// gpuScryptDigestEqualCPURef accepts LE or byte-reversed OpenCL digests vs golang.org/x/crypto/scrypt.
func gpuScryptDigestEqualCPURef(gpu, ref []byte) bool {
	if len(gpu) != 32 || len(ref) != 32 {
		return false
	}
	if bytes.Equal(gpu, ref) {
		return true
	}
	dup := make([]byte, 32)
	copy(dup, gpu)
	reverseBytesInPlace(dup)
	return bytes.Equal(dup, ref)
}

func scryptPowDigestPickLE(raw32, targetLE []byte) ([]byte, bool) {
	if len(raw32) != 32 || len(targetLE) != 32 {
		return nil, false
	}
	if hashMeetsTargetLE(raw32, targetLE) {
		return raw32, true
	}
	dup := make([]byte, 32)
	copy(dup, raw32)
	reverseBytesInPlace(dup)
	if hashMeetsTargetLE(dup, targetLE) {
		return dup, true
	}
	return nil, false
}

func hashMeetsTargetLE(hashLE, targetLE []byte) bool {
	if len(hashLE) != 32 || len(targetLE) != 32 {
		return false
	}
	for i := 31; i >= 0; i-- {
		if hashLE[i] < targetLE[i] {
			return true
		}
		if hashLE[i] > targetLE[i] {
			return false
		}
	}
	return true
}

func targetBytesLE(bits uint32) []byte {
	targetBig := pow.CompactToBig(bits)
	targetBytes := make([]byte, 32)
	tb := targetBig.Bytes()
	if len(tb) > 32 {
		tb = tb[len(tb)-32:]
	}
	copy(targetBytes[32-len(tb):], tb)
	reverseBytesInPlace(targetBytes)
	return targetBytes
}
