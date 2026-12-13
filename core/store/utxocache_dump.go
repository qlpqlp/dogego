// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"encoding/hex"
)

// UtxoDumpRow is one unspent output for dumptxoutset export.
type UtxoDumpRow struct {
	TxID     string
	Vout     uint32
	Value    int64
	Height   int64
	Coinbase bool
	PkScript []byte
}

// DumpRows returns all cached UTXOs sorted by outpoint (txid, vout).
func (u *UtxoCache) DumpRows() []UtxoDumpRow {
	if u == nil {
		return nil
	}
	out := make([]UtxoDumpRow, 0, 1024)
	_ = u.forEachCoinSorted(func(k [36]byte, e UtxoEntry) bool {
		var h [32]byte
		copy(h[:], k[:32])
		out = append(out, UtxoDumpRow{
			TxID:     displayTxidFromLE(h),
			Vout:     binary.LittleEndian.Uint32(k[32:]),
			Value:    e.Value,
			Height:   e.Height,
			Coinbase: e.Coinbase,
			PkScript: append([]byte(nil), e.PkScript...),
		})
		return true
	})
	return out
}

func displayTxidFromLE(h [32]byte) string {
	b := make([]byte, 32)
	for i := 0; i < 32; i++ {
		b[i] = h[31-i]
	}
	return hex.EncodeToString(b)
}
