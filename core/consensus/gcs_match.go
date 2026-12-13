// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"dogego/wire"
)

// DecodeBasicFilterHashed returns sorted Golomb-Rice hashed keys from a BIP158 basic filter.
func DecodeBasicFilterHashed(encoded []byte) ([]uint64, error) {
	if len(encoded) == 0 {
		return nil, nil
	}
	r := bytes.NewReader(encoded)
	n, err := wire.ReadCompactSize(r)
	if err != nil {
		return nil, err
	}
	bitData, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	// Each Golomb-Rice element needs at least P+1 bits.
	if n > uint64(len(bitData))*8/uint64(BasicFilterP+1) {
		return nil, fmt.Errorf("basic filter: element count %d exceeds data", n)
	}
	br := newBitReader(bitData)
	keys := make([]uint64, 0, n)
	var last uint64
	for i := uint64(0); i < n; i++ {
		delta, err := br.readGolombRice(BasicFilterP)
		if err != nil {
			return nil, err
		}
		v := delta
		if i > 0 {
			v = last + delta
		}
		keys = append(keys, v)
		last = v
	}
	return keys, nil
}

// BasicFilterMayContainScript reports whether script may appear in the basic filter (BIP158; false positives possible).
func BasicFilterMayContainScript(blockHashLE [32]byte, encoded []byte, script []byte) (bool, error) {
	return BasicFilterMayContainAny(blockHashLE, encoded, [][]byte{script})
}

// BasicFilterMayContainAny reports whether any script may appear in the basic filter.
// The Golomb-Rice set is decoded once. OP_RETURN scripts are ignored, same as
// BasicFilterMayContainScript. A false result with a nil error means none of the
// scripts are in the filter, so a wallet rescan can skip the block body.
func BasicFilterMayContainAny(blockHashLE [32]byte, encoded []byte, scripts [][]byte) (bool, error) {
	if len(encoded) == 0 {
		return false, nil
	}
	var anyReal bool
	for _, script := range scripts {
		if len(script) > 0 && script[0] != 0x6a {
			anyReal = true
			break
		}
	}
	if !anyReal {
		return false, nil
	}
	keys, err := DecodeBasicFilterHashed(encoded)
	if err != nil || len(keys) == 0 {
		return false, err
	}
	k0 := binary.LittleEndian.Uint64(blockHashLE[0:8])
	k1 := binary.LittleEndian.Uint64(blockHashLE[8:16])
	span := uint64(len(keys)) * BasicFilterM
	for _, script := range scripts {
		if len(script) == 0 || script[0] == 0x6a {
			continue
		}
		target := fastRange64(SipHash24(k0, k1, script), span)
		if gcsHas(keys, target) {
			return true, nil
		}
	}
	return false, nil
}

// gcsHas reports whether target is in a sorted Golomb-Rice key list.
func gcsHas(keys []uint64, target uint64) bool {
	lo, hi := 0, len(keys)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if keys[mid] < target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo < len(keys) && keys[lo] == target
}

type bitReader struct {
	data  []byte
	pos   int
	bit   uint8
	avail int // bits left in current byte (0 = load next)
}

func newBitReader(data []byte) *bitReader {
	return &bitReader{data: data}
}

func (r *bitReader) readBit() (bool, error) {
	if r.avail == 0 {
		if r.pos >= len(r.data) {
			return false, errors.New("gcs bitstream underrun")
		}
		r.bit = r.data[r.pos]
		r.pos++
		r.avail = 8
	}
	b := (r.bit >> (r.avail - 1)) & 1
	r.avail--
	return b == 1, nil
}

func (r *bitReader) readBits(n int) (uint64, error) {
	var v uint64
	for i := 0; i < n; i++ {
		b, err := r.readBit()
		if err != nil {
			return 0, err
		}
		if b {
			v |= 1 << uint(n-1-i)
		}
	}
	return v, nil
}

func (r *bitReader) readGolombRice(p int) (uint64, error) {
	var quotient uint64
	for {
		b, err := r.readBit()
		if err != nil {
			return 0, err
		}
		if !b {
			break
		}
		quotient++
	}
	remainder, err := r.readBits(p)
	if err != nil {
		return 0, err
	}
	return (quotient << uint(p)) | remainder, nil
}
