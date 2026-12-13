// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"testing"
)

func TestCheckCountFitsRejectsCountLargerThanPayload(t *testing.T) {
	r := bytes.NewReader(make([]byte, 100))
	if err := CheckCountFits(r, 2, 41, "inputs"); err != nil {
		t.Fatalf("2 inputs fit in 100 bytes: %v", err)
	}
	if err := CheckCountFits(r, 3, 41, "inputs"); err == nil {
		t.Fatal("3 inputs of 41 bytes cannot fit in 100 bytes")
	}
	if err := CheckCountFits(r, 1<<62, 1, "items"); err == nil {
		t.Fatal("huge count must be rejected before allocation")
	}
}

// Test-only hostile payload: version + a CompactSize claiming ~2^32 inputs and no data.
func TestReadTxHugeInputCountDoesNotAllocate(t *testing.T) {
	raw := []byte{1, 0, 0, 0, 0xfe, 0xff, 0xff, 0xff, 0xff}
	if _, err := DeserializeTx(raw); err == nil {
		t.Fatal("expected error for input count larger than payload")
	}
}

// Test-only hostile header: command "tx" with a 32 MiB length but no payload bytes.
func TestReadMessageMaxRejectsOversizedPayload(t *testing.T) {
	magic := [4]byte{0xfa, 0xbf, 0xb5, 0xda}
	hdr := make([]byte, 24)
	copy(hdr[0:4], magic[:])
	copy(hdr[4:16], "tx")
	hdr[16], hdr[17], hdr[18], hdr[19] = 0, 0, 0, 2 // 32 MiB
	if _, _, err := ReadMessageMax(bytes.NewReader(hdr), magic, 64*1024); err == nil {
		t.Fatal("payload over the cap must be refused")
	}
	if _, _, err := ReadMessage(bytes.NewReader(hdr), magic); err == nil {
		t.Fatal("truncated 32 MiB payload must error, not hang or succeed")
	}
}
