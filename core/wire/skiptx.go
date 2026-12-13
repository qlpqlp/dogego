// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"encoding/binary"
	"fmt"
)

const maxSkipVarIntSlice = 100000

// skipTxRaw advances off past one serialized transaction without allocating Tx structs.
// Used by ValidateBlockPayloadFast (MemeBlocks download-path parse check).
func skipTxRaw(data []byte, off *int) error {
	if *off+4 > len(data) {
		return fmt.Errorf("truncated tx version")
	}
	*off += 4
	isSegwit := false
	if *off+2 <= len(data) && data[*off] == 0 && data[*off+1] == 1 {
		isSegwit = true
		*off += 2
	}
	nin, err := readVarIntAt(data, off)
	if err != nil {
		return err
	}
	if nin > maxSkipVarIntSlice {
		return fmt.Errorf("vin too large")
	}
	for i := uint64(0); i < nin; i++ {
		if *off+36 > len(data) {
			return fmt.Errorf("truncated txin")
		}
		*off += 36
		slen, err := readVarIntAt(data, off)
		if err != nil {
			return err
		}
		if !offsetAdd(off, slen, len(data)) {
			return fmt.Errorf("truncated scriptSig")
		}
		if *off+4 > len(data) {
			return fmt.Errorf("truncated sequence")
		}
		*off += 4
	}
	nout, err := readVarIntAt(data, off)
	if err != nil {
		return err
	}
	if nout > maxSkipVarIntSlice {
		return fmt.Errorf("vout too large")
	}
	for i := uint64(0); i < nout; i++ {
		if *off+8 > len(data) {
			return fmt.Errorf("truncated value")
		}
		*off += 8
		slen, err := readVarIntAt(data, off)
		if err != nil {
			return err
		}
		if !offsetAdd(off, slen, len(data)) {
			return fmt.Errorf("truncated pk_script")
		}
	}
	if isSegwit {
		for i := uint64(0); i < nin; i++ {
			nstk, err := readVarIntAt(data, off)
			if err != nil {
				return err
			}
			for j := uint64(0); j < nstk; j++ {
				elen, err := readVarIntAt(data, off)
				if err != nil {
					return err
				}
				if !offsetAdd(off, elen, len(data)) {
					return fmt.Errorf("truncated witness")
				}
			}
		}
	}
	if *off+4 > len(data) {
		return fmt.Errorf("truncated locktime")
	}
	*off += 4
	return nil
}

func skipAuxPowRaw(data []byte, off *int) error {
	if err := skipTxRaw(data, off); err != nil {
		return fmt.Errorf("auxpow coinbase: %w", err)
	}
	if *off+32 > len(data) {
		return fmt.Errorf("auxpow hashblock truncated")
	}
	*off += 32
	nMB, err := readVarIntAt(data, off)
	if err != nil {
		return err
	}
	if nMB > 64 {
		return fmt.Errorf("auxpow merkle branch too long")
	}
	if !offsetAdd(off, nMB*32, len(data)) {
		return fmt.Errorf("auxpow merkle branch truncated")
	}
	if *off+4 > len(data) {
		return fmt.Errorf("auxpow merkle index truncated")
	}
	*off += 4
	nCB, err := readVarIntAt(data, off)
	if err != nil {
		return err
	}
	if nCB > 64 {
		return fmt.Errorf("auxpow chain merkle branch too long")
	}
	if !offsetAdd(off, nCB*32, len(data)) {
		return fmt.Errorf("auxpow chain merkle branch truncated")
	}
	if *off+4 > len(data) {
		return fmt.Errorf("auxpow chain index truncated")
	}
	*off += 4
	if *off+80 > len(data) {
		return fmt.Errorf("auxpow parent header truncated")
	}
	*off += 80
	return nil
}

// txsOffset returns the byte offset of the compact-size tx count in a serialized block.
func txsOffset(block []byte) (int, error) {
	if len(block) < 81 {
		return 0, fmt.Errorf("block too short")
	}
	off := 80
	ver := int32(binary.LittleEndian.Uint32(block[0:4]))
	if isAuxPowVersion(ver) {
		if err := skipAuxPowRaw(block, &off); err != nil {
			return 0, err
		}
	}
	return off, nil
}

func readVarIntAt(data []byte, off *int) (uint64, error) {
	if *off >= len(data) {
		return 0, fmt.Errorf("varint truncated")
	}
	n := data[*off]
	*off++
	if n < 0xfd {
		return uint64(n), nil
	}
	switch n {
	case 0xfd:
		if *off+2 > len(data) {
			return 0, fmt.Errorf("varint truncated")
		}
		v := binary.LittleEndian.Uint16(data[*off:])
		*off += 2
		return uint64(v), nil
	case 0xfe:
		if *off+4 > len(data) {
			return 0, fmt.Errorf("varint truncated")
		}
		v := binary.LittleEndian.Uint32(data[*off:])
		*off += 4
		return uint64(v), nil
	default:
		if *off+8 > len(data) {
			return 0, fmt.Errorf("varint truncated")
		}
		v := binary.LittleEndian.Uint64(data[*off:])
		*off += 8
		return v, nil
	}
}

func offsetAdd(off *int, n uint64, limit int) bool {
	if n > uint64(limit) {
		return false
	}
	next := *off + int(n)
	if next < *off || next > limit {
		return false
	}
	*off = next
	return true
}

// skipParseBlockTxs walks every tx in a block payload without hashing (structure only).
func skipParseBlockTxs(raw []byte) error {
	off, err := txsOffset(raw)
	if err != nil {
		return err
	}
	nTx, err := readVarIntAt(raw, &off)
	if err != nil {
		return err
	}
	if nTx == 0 || nTx > 200000 {
		return fmt.Errorf("bad tx count %d", nTx)
	}
	for i := uint64(0); i < nTx; i++ {
		if err := skipTxRaw(raw, &off); err != nil {
			return fmt.Errorf("tx %d: %w", i, err)
		}
	}
	if off != len(raw) {
		return fmt.Errorf("block trailing bytes %d", len(raw)-off)
	}
	return nil
}
