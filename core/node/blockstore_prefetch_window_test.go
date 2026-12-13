// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"

	"dogego/store"
	"dogego/wire"
)

func TestCollectPrefetchKeysSkipsOutputsCreatedInWindow(t *testing.T) {
	parent := &wire.Tx{Vout: []wire.TxOut{{Value: 50, PkScript: []byte{0x51}}}}
	child := &wire.Tx{
		Vin:  []wire.TxIn{{PrevHash: parent.TxHash(), PrevIdx: 0}},
		Vout: []wire.TxOut{{Value: 40, PkScript: []byte{0x51}}},
	}
	var outside [32]byte
	outside[0] = 0xab
	external := &wire.Tx{
		Vin:  []wire.TxIn{{PrevHash: outside, PrevIdx: 3}},
		Vout: []wire.TxOut{{Value: 10, PkScript: []byte{0x51}}},
	}
	keys := collectPrefetchKeys([][]*wire.Tx{{parent, child}, {external}})
	if len(keys) != 1 {
		t.Fatalf("keys=%d want 1 (in-window spend must not be prefetched)", len(keys))
	}
	want := store.UtxoOutpointKey(outside, 3)
	if keys[0] != want {
		t.Fatalf("key %x want %x", keys[0], want)
	}
}

func TestDropPrefetchedSpendsRemovesConsumedCoins(t *testing.T) {
	var prev [32]byte
	prev[0] = 0xcd
	key := store.UtxoOutpointKey(prev, 1)
	all := map[[36]byte]store.UtxoEntry{
		key: {Value: 100, Height: 4},
	}
	tx := &wire.Tx{Vin: []wire.TxIn{{PrevHash: prev, PrevIdx: 1}}}
	dropPrefetchedSpends(all, []*wire.Tx{tx})
	if _, ok := all[key]; ok {
		t.Fatal("spent outpoint still in the window snapshot")
	}
}
