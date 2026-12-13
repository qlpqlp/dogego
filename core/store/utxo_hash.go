// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"sort"

	"dogego/pow"
	"dogego/wire"
)

func hashSerializedHex(h [32]byte) string {
	for i := 0; i < 16; i++ {
		h[i], h[31-i] = h[31-i], h[i]
	}
	return hex.EncodeToString(h[:])
}

// hashUTXOSetLE implements Dogecoin Core GetUTXOStats hash_serialized (blockchain.cpp).
func (u *UtxoCache) hashUTXOSetLE(bestLE [32]byte) [32]byte {
	if u == nil {
		return [32]byte{}
	}
	// Keys are txid-major in sorted order, so outputs of one transaction arrive
	// together: only that transaction's outputs are buffered (the vout suffix is
	// little-endian and must be re-ordered numerically), never the whole set.
	type out struct {
		vout   uint32
		value  int64
		script []byte
	}
	h := sha256.New()
	_, _ = h.Write(bestLE[:])
	var curTx [32]byte
	var outs []out
	have := false
	flushTx := func() {
		if !have {
			return
		}
		sort.Slice(outs, func(i, j int) bool { return outs[i].vout < outs[j].vout })
		_, _ = h.Write(curTx[:])
		for _, o := range outs {
			_ = wire.WriteVarInt(h, uint64(o.vout)+1)
			_ = binary.Write(h, binary.LittleEndian, o.value)
			_ = wire.WriteVarInt(h, uint64(len(o.script)))
			_, _ = h.Write(o.script)
		}
		_ = wire.WriteVarInt(h, 0)
		outs = outs[:0]
	}
	_ = u.forEachCoinSorted(func(k [36]byte, e UtxoEntry) bool {
		var txid [32]byte
		copy(txid[:], k[:32])
		if !have || txid != curTx {
			flushTx()
			curTx = txid
			have = true
		}
		outs = append(outs, out{
			vout:   binary.LittleEndian.Uint32(k[32:36]),
			value:  e.Value,
			script: append([]byte(nil), e.PkScript...),
		})
		return true
	})
	flushTx()
	var first [32]byte
	copy(first[:], h.Sum(nil))
	return sha256.Sum256(first[:])
}

// SerializedHashLE returns Core-compatible hash_serialized for best block hash (internal LE).
func (u *UtxoCache) SerializedHashLE(bestLE [32]byte) string {
	return hashSerializedHex(u.hashUTXOSetLE(bestLE))
}

// SerializedHashAtTip uses the header journal tip block hash as DB_BEST_BLOCK for hashing.
func (u *UtxoCache) SerializedHashAtTip(j *HeaderJournal) string {
	if u == nil {
		return hashSerializedHex([32]byte{})
	}
	if j == nil {
		return u.SerializedHashLE([32]byte{})
	}
	h80, err := j.ReadHeaderAt(u.TipHeight())
	if err != nil {
		return u.SerializedHashLE([32]byte{})
	}
	return u.SerializedHashLE(pow.BlockHashLE(h80))
}
