// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
)

// FilterRowsByScriptSet returns UTXO rows whose pkScript is in set without sorting the
// full chain set. The scan streams the on-disk chainstate without holding the cache lock.
func (u *UtxoCache) FilterRowsByScriptSet(scriptSet map[string]struct{}, maxResults int) []UtxoDumpRow {
	if u == nil || len(scriptSet) == 0 {
		return nil
	}
	out := make([]UtxoDumpRow, 0, minInt(len(scriptSet)*4, 64))
	u.forEachCoin(func(k [36]byte, e UtxoEntry) bool {
		if _, ok := scriptSet[string(e.PkScript)]; !ok {
			return true
		}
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
		return maxResults <= 0 || len(out) < maxResults
	})
	return out
}

// SumRowsMatching sums value/count for rows where match(pkScript) is true (no full sort/copy).
func (u *UtxoCache) SumRowsMatching(match func(pkScript []byte) bool) (totalKoinu int64, count int) {
	if u == nil || match == nil {
		return 0, 0
	}
	u.forEachCoin(func(_ [36]byte, e UtxoEntry) bool {
		if match(e.PkScript) {
			totalKoinu += e.Value
			count++
		}
		return true
	})
	return totalKoinu, count
}

// ForEachRow visits every UTXO without sorting. fn returns false to stop early.
// row.PkScript is only valid inside fn; copy it to retain.
func (u *UtxoCache) ForEachRow(fn func(row UtxoDumpRow) bool) {
	if u == nil || fn == nil {
		return
	}
	u.forEachCoin(func(k [36]byte, e UtxoEntry) bool {
		var h [32]byte
		copy(h[:], k[:32])
		return fn(UtxoDumpRow{
			TxID:     displayTxidFromLE(h),
			Vout:     binary.LittleEndian.Uint32(k[32:]),
			Value:    e.Value,
			Height:   e.Height,
			Coinbase: e.Coinbase,
			PkScript: e.PkScript,
		})
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
