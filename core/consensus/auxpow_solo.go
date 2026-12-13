// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"encoding/binary"

	"dogego/pow"
	"dogego/wire"
)

// parentSoloBits is a non-zero nBits for the throwaway parent header.
// Parent-chain difficulty is not validated; child nBits is the real scrypt target.
const parentSoloBits = uint32(0x1e0ffff0)

// BuildSoloAuxPow builds a merge-mining AuxPoW for in-process solo (no Litecoin node).
// The parent coinbase commits to the child block hash with the standard fabe'mm' tag.
// Caller must mine ParentHeader80 nonce so parent scrypt meets the child nBits, then
// set HashBlock to the parent header hash.
func BuildSoloAuxPow(child80 []byte, now uint32) (*wire.AuxPow, error) {
	if len(child80) != 80 {
		return nil, errAuxChildHeaderSize
	}
	if now == 0 {
		now = 1
	}
	childHash := pow.BlockHashLE(child80)
	rootScript := reverse32(childHash)

	const merkleHeight = uint(0)
	const merkleNonce = uint32(0)
	chainID := chainIDFromVersion(nVersionLE(child80))
	chainIndex := int32(pow.AuxExpectedIndex(merkleNonce, chainID, merkleHeight))

	var sizeNonce [8]byte
	binary.LittleEndian.PutUint32(sizeNonce[0:4], uint32(1)<<merkleHeight)
	binary.LittleEndian.PutUint32(sizeNonce[4:8], merkleNonce)

	scriptSig := make([]byte, 0, len(wire.MergedMiningHeader)+32+8)
	scriptSig = append(scriptSig, wire.MergedMiningHeader...)
	scriptSig = append(scriptSig, rootScript[:]...)
	scriptSig = append(scriptSig, sizeNonce[:]...)

	parentCB := &wire.Tx{
		Version:  1,
		LockTime: 0,
		Vin: []wire.TxIn{{
			PrevHash: [32]byte{},
			PrevIdx:  0xffffffff,
			Script:   scriptSig,
			Sequence: 0xffffffff,
		}},
		Vout: []wire.TxOut{{
			Value:    0,
			PkScript: []byte{0x6a}, // OP_RETURN; parent outputs are not consensus-checked
		}},
	}
	merkleRoot := parentCB.TxHash()

	var parent80 [80]byte
	binary.LittleEndian.PutUint32(parent80[0:4], 1)
	parent80[4] = 1 // non-zero prev (zero prev is rejected)
	copy(parent80[36:68], merkleRoot[:])
	binary.LittleEndian.PutUint32(parent80[68:72], now)
	binary.LittleEndian.PutUint32(parent80[72:76], parentSoloBits)

	aux := &wire.AuxPow{
		Coinbase:       parentCB,
		HashBlock:      pow.BlockHashLE(parent80[:]),
		MerkleBranch:   nil,
		MerkleIndex:    0,
		ChainBranch:    nil,
		ChainIndex:     chainIndex,
		ParentHeader80: parent80,
	}
	return aux, nil
}

type auxChildHeaderSizeError struct{}

func (auxChildHeaderSizeError) Error() string { return "auxpow child header must be 80 bytes" }

var errAuxChildHeaderSize auxChildHeaderSizeError

func reverse32(in [32]byte) [32]byte {
	var out [32]byte
	for i := 0; i < 32; i++ {
		out[i] = in[31-i]
	}
	return out
}
