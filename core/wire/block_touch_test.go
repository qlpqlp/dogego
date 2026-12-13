// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wire

import (
	"bytes"
	"encoding/binary"
	"testing"
)

type scriptProbe struct {
	script []byte
	prev   [32]byte
	vout   uint32
	spend  bool
}

func (p *scriptProbe) SpendsOutpoint(prev []byte, vout uint32) bool {
	return p.spend && vout == p.vout && bytes.Equal(prev, p.prev[:])
}

func (p *scriptProbe) TracksScript(pk []byte) bool {
	return bytes.Equal(pk, p.script)
}

type alwaysSpend struct{}

func (alwaysSpend) SpendsOutpoint([]byte, uint32) bool { return true }
func (alwaysSpend) TracksScript([]byte) bool           { return false }

func wrapBlock(t *testing.T, version uint32, aux []byte, txs ...*Tx) []byte {
	t.Helper()
	var hdr [80]byte
	binary.LittleEndian.PutUint32(hdr[0:4], version)
	raws := make([][]byte, len(txs))
	for i, tx := range txs {
		b, err := tx.Serialize()
		if err != nil {
			t.Fatal(err)
		}
		raws[i] = b
	}
	blk, err := SerializeBlockFromTxRaws(hdr, aux, raws)
	if err != nil {
		t.Fatal(err)
	}
	return blk
}

func coinbaseTx() *Tx {
	return &Tx{
		Version: 1,
		Vin:     []TxIn{{PrevIdx: 0xffffffff, Script: []byte{0x01, 0x02}, Sequence: 0xffffffff}},
		Vout:    []TxOut{{Value: 50e8, PkScript: []byte{0x51}}},
	}
}

func TestBlockTouchesWalletPositions(t *testing.T) {
	script := []byte{0x76, 0xa9, 0x14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 0x88, 0xac}
	other := []byte{0x76, 0xa9, 0x14, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0x88, 0xac}

	miss := wrapBlock(t, 1, nil, coinbaseTx(), &Tx{
		Version: 1,
		Vin:     []TxIn{{PrevHash: [32]byte{9}, PrevIdx: 1, Script: append([]byte(nil), script...), Sequence: 0xffffffff}},
		Vout:    []TxOut{{Value: 1, PkScript: []byte{0x51}}},
	})
	if hit, err := BlockTouchesWallet(miss, &scriptProbe{script: script}); err != nil || hit {
		t.Fatalf("scriptSig bytes are not an output hit=%v err=%v", hit, err)
	}

	pay := wrapBlock(t, 1, nil, coinbaseTx(), &Tx{
		Version: 1,
		Vin:     []TxIn{{PrevHash: [32]byte{9}, PrevIdx: 1, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []TxOut{{Value: 1, PkScript: script}, {Value: 2, PkScript: other}},
	})
	if hit, err := BlockTouchesWallet(pay, &scriptProbe{script: script}); err != nil || !hit {
		t.Fatalf("output script hit=%v err=%v", hit, err)
	}
	if hit, err := BlockTouchesWallet(pay, &scriptProbe{script: []byte{0x51, 0x52}}); err != nil || hit {
		t.Fatalf("unrelated script hit=%v err=%v", hit, err)
	}

	var prev [32]byte
	prev[0] = 0xab
	prev[31] = 0xcd
	spend := wrapBlock(t, 1, nil, &Tx{
		Version: 1,
		Vin:     []TxIn{{PrevHash: prev, PrevIdx: 4, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []TxOut{{Value: 1, PkScript: []byte{0x51}}},
	})
	if hit, err := BlockTouchesWallet(spend, &scriptProbe{prev: prev, vout: 4, spend: true}); err != nil || !hit {
		t.Fatalf("prevout hit=%v err=%v", hit, err)
	}
	if hit, err := BlockTouchesWallet(spend, &scriptProbe{prev: prev, vout: 5, spend: true}); err != nil || hit {
		t.Fatalf("different vout hit=%v err=%v", hit, err)
	}

	cb := wrapBlock(t, 1, nil, coinbaseTx())
	if hit, err := BlockTouchesWallet(cb, alwaysSpend{}); err != nil || hit {
		t.Fatalf("coinbase null prevout hit=%v err=%v", hit, err)
	}
}

func TestBlockTouchesWalletAuxPowAndWitness(t *testing.T) {
	script := []byte{0x76, 0xa9, 0x14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 0x88, 0xac}
	parent := &Tx{
		Version: 1,
		Vin:     []TxIn{{PrevIdx: 0xffffffff, Script: []byte{0x03}, Sequence: 0xffffffff}},
		Vout:    []TxOut{{Value: 1, PkScript: script}},
	}
	aux, err := SerializeAuxPow(&AuxPow{Coinbase: parent})
	if err != nil {
		t.Fatal(err)
	}
	// Parent coinbase pays the script. The Dogecoin tx does not.
	onlyParent := wrapBlock(t, 1|(1<<8), aux, coinbaseTx())
	if hit, err := BlockTouchesWallet(onlyParent, &scriptProbe{script: script}); err != nil || hit {
		t.Fatalf("parent chain output hit=%v err=%v", hit, err)
	}
	dogePay := wrapBlock(t, 1|(1<<8), aux, coinbaseTx(), &Tx{
		Version: 1,
		Vin:     []TxIn{{PrevHash: [32]byte{3}, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []TxOut{{Value: 5, PkScript: script}},
	})
	if hit, err := BlockTouchesWallet(dogePay, &scriptProbe{script: script}); err != nil || !hit {
		t.Fatalf("auxpow doge output hit=%v err=%v", hit, err)
	}

	wit := &Tx{
		Version: 2,
		Vin: []TxIn{{
			PrevHash: [32]byte{4}, PrevIdx: 1, Script: []byte{0x00}, Sequence: 0xffffffff,
			Witness: [][]byte{{0x30, 0x01}, {0x21, 0x02}},
		}},
		Vout: []TxOut{{Value: 9, PkScript: script}},
	}
	raw := wrapBlock(t, 1, nil, coinbaseTx(), wit)
	if hit, err := BlockTouchesWallet(raw, &scriptProbe{script: script}); err != nil || !hit {
		t.Fatalf("witness output hit=%v err=%v", hit, err)
	}
	if err := ForEachBlockTx(raw, func(uint32, *Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestBlockTouchesWalletAgreesWithParser(t *testing.T) {
	script := []byte{0x76, 0xa9, 0x14, 9, 8, 7, 6, 5, 4, 3, 2, 1, 1, 2, 3, 4, 5, 6, 7, 8, 9, 8, 7, 0x88, 0xac}
	var txs []*Tx
	txs = append(txs, coinbaseTx())
	for i := 0; i < 40; i++ {
		var prev [32]byte
		prev[0] = byte(i + 1)
		pk := []byte{0x51}
		if i == 17 {
			pk = script
		}
		txs = append(txs, &Tx{
			Version: 1,
			Vin: []TxIn{
				{PrevHash: prev, PrevIdx: uint32(i), Script: bytes.Repeat([]byte{0xab}, 20), Sequence: 0xffffffff},
				{PrevHash: [32]byte{0xff}, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff},
			},
			Vout: []TxOut{{Value: int64(1000 + i), PkScript: pk}, {Value: 2, PkScript: []byte{0x52}}},
		})
	}
	raw := wrapBlock(t, 1, nil, txs...)
	var saw bool
	if err := ForEachBlockTx(raw, func(_ uint32, tx *Tx) error {
		for _, o := range tx.Vout {
			if bytes.Equal(o.PkScript, script) {
				saw = true
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !saw {
		t.Fatal("fixture lost the output")
	}
	hit, err := BlockTouchesWallet(raw, &scriptProbe{script: script})
	if err != nil || !hit {
		t.Fatalf("walker hit=%v err=%v", hit, err)
	}
	miss, err := BlockTouchesWallet(raw, &scriptProbe{script: bytes.Repeat([]byte{0xee}, 25)})
	if err != nil || miss {
		t.Fatalf("walker miss hit=%v err=%v", miss, err)
	}
}

func BenchmarkBlockTouchesWalletMiss(b *testing.B) {
	var txs []*Tx
	txs = append(txs, coinbaseTx())
	pk := []byte{0x76, 0xa9, 0x14}
	pk = append(pk, bytes.Repeat([]byte{0x11}, 20)...)
	pk = append(pk, 0x88, 0xac)
	for i := 0; i < 200; i++ {
		var prev [32]byte
		prev[0] = byte(i)
		prev[1] = byte(i >> 8)
		txs = append(txs, &Tx{
			Version: 1,
			Vin:     []TxIn{{PrevHash: prev, PrevIdx: uint32(i % 5), Script: []byte{0x00}, Sequence: 0xffffffff}},
			Vout:    []TxOut{{Value: 1000, PkScript: pk}, {Value: 2000, PkScript: []byte{0x51}}},
		})
	}
	var hdr [80]byte
	binary.LittleEndian.PutUint32(hdr[0:4], 1)
	raws := make([][]byte, len(txs))
	for i, tx := range txs {
		enc, err := tx.Serialize()
		if err != nil {
			b.Fatal(err)
		}
		raws[i] = enc
	}
	raw, err := SerializeBlockFromTxRaws(hdr, nil, raws)
	if err != nil {
		b.Fatal(err)
	}
	want := bytes.Repeat([]byte{0x22}, 25)
	p := &scriptProbe{script: want}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hit, err := BlockTouchesWallet(raw, p)
		if err != nil || hit {
			b.Fatalf("hit=%v err=%v", hit, err)
		}
	}
}
