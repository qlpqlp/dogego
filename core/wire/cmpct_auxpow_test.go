// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

// Dogecoin serializes the full CBlockHeader (pure header + CAuxPow) inside
// cmpctblock. Build → encode → decode → reconstruct must round-trip an AuxPoW
// block byte for byte; the mainnet symptom of getting this wrong was every
// compact block failing with "cmpct trailing N bytes".
func TestCmpctAuxpowRoundTrip(t *testing.T) {
	raw := minimalAuxpowBlockRaw(t)
	hs, err := BuildHeaderAndShortIDsFromBlock(raw, 7)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(hs.AuxWire) == 0 {
		t.Fatal("expected AuxWire on an auxpow header")
	}
	enc, err := EncodeHeaderAndShortIDs(hs)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	dec, err := DecodeHeaderAndShortIDs(enc)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !bytes.Equal(dec.AuxWire, hs.AuxWire) {
		t.Fatal("AuxWire changed across encode/decode")
	}
	if dec.Nonce != 7 || len(dec.Prefilled) != 1 || dec.Prefilled[0].Index != 0 {
		t.Fatalf("decoded shape: nonce=%d prefilled=%d", dec.Nonce, len(dec.Prefilled))
	}
	got, err := ReconstructBlockFromCmpct(dec, nil, nil)
	if err != nil {
		t.Fatalf("reconstruct: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("reconstructed block differs from original (%d vs %d bytes)", len(got), len(raw))
	}
}

func TestEncodeHeaderAndShortIDs_auxpowWithoutBlobRejected(t *testing.T) {
	var hdr [80]byte
	binary.LittleEndian.PutUint32(hdr[0:4], 1|(1<<8))
	hs := &HeaderAndShortIDs{Header80: hdr, Nonce: 1, Prefilled: []PrefilledTransaction{{Index: 0, Tx: minimalCoinbaseRaw()}}}
	if _, err := EncodeHeaderAndShortIDs(hs); err == nil || !strings.Contains(err.Error(), "auxpow") {
		t.Fatalf("want auxpow encode error, got %v", err)
	}
	if _, err := ReconstructBlockFromCmpct(hs, nil, nil); err == nil || !strings.Contains(err.Error(), "auxpow") {
		t.Fatalf("want auxpow reconstruct error, got %v", err)
	}
}

// Non-AuxPoW headers must not grow an aux section.
func TestCmpctNonAuxpowHasNoAuxWire(t *testing.T) {
	hdr := make([]byte, 80)
	binary.LittleEndian.PutUint32(hdr[0:4], 1)
	var block bytes.Buffer
	_, _ = block.Write(hdr)
	_ = WriteCompactSize(&block, 1)
	_, _ = block.Write(minimalCoinbaseRaw())
	hs, err := BuildHeaderAndShortIDsFromBlock(block.Bytes(), 3)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(hs.AuxWire) != 0 {
		t.Fatal("AuxWire must be empty for a non-auxpow header")
	}
	enc, err := EncodeHeaderAndShortIDs(hs)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if _, err := DecodeHeaderAndShortIDs(enc); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

// minimalCoinbaseRaw is a test-only one-input/one-output coinbase tx.
func minimalCoinbaseRaw() []byte {
	var coin bytes.Buffer
	_ = binary.Write(&coin, binary.LittleEndian, int32(1))
	_ = WriteCompactSize(&coin, 1)
	var zeros [32]byte
	_, _ = coin.Write(zeros[:])
	_ = binary.Write(&coin, binary.LittleEndian, uint32(0xffffffff))
	_ = WriteCompactSize(&coin, 1)
	_, _ = coin.Write([]byte{0x00})
	_ = binary.Write(&coin, binary.LittleEndian, uint32(0xffffffff))
	_ = WriteCompactSize(&coin, 1)
	_ = binary.Write(&coin, binary.LittleEndian, int64(1))
	_ = WriteCompactSize(&coin, 1)
	_, _ = coin.Write([]byte{0x51})
	_ = binary.Write(&coin, binary.LittleEndian, uint32(0))
	return coin.Bytes()
}

// wellFormedAuxPowBytes is a test-only CAuxPow blob whose parent coinbase is a
// complete tx (version, vin, vout, locktime) so ReadAuxPow consumes exactly
// these bytes: coinbase · hashBlock · merkle branch(1) · index · chain branch(0)
// · index · parent header.
func wellFormedAuxPowBytes() []byte {
	var b bytes.Buffer
	_, _ = b.Write(minimalCoinbaseRaw())
	var z [32]byte
	_, _ = b.Write(z[:])
	_ = WriteCompactSize(&b, 1)
	_, _ = b.Write(z[:])
	_ = binary.Write(&b, binary.LittleEndian, int32(0))
	_ = WriteCompactSize(&b, 0)
	_ = binary.Write(&b, binary.LittleEndian, int32(0))
	var parent [80]byte
	_, _ = b.Write(parent[:])
	return b.Bytes()
}

// minimalAuxpowBlockRaw is a test-only AuxPoW-versioned block: 80-byte header,
// CAuxPow blob, one coinbase tx.
func minimalAuxpowBlockRaw(t *testing.T) []byte {
	t.Helper()
	inner := wellFormedAuxPowBytes()
	hdr := make([]byte, 80)
	binary.LittleEndian.PutUint32(hdr[0:4], 1|(1<<8))
	var block bytes.Buffer
	_, _ = block.Write(hdr)
	_, _ = block.Write(inner)
	_ = WriteCompactSize(&block, 1)
	_, _ = block.Write(minimalCoinbaseRaw())
	return block.Bytes()
}
