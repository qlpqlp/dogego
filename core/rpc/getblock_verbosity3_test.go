// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"bytes"
	"encoding/json"
	"testing"

	"dogego/pow"
	"dogego/primitives"
	"dogego/store"
	"dogego/wire"
)

// testOnlyVerbosity3Block is a test-only fixture: a coinbase and a second
// transaction that spends it in the same block, so the prevout resolves
// without a tx index. It is not chain data.
func testOnlyVerbosity3Block(t *testing.T) (HeaderJournal, *store.RawBlockStore) {
	t.Helper()
	p2pkh := append([]byte{0x76, 0xa9, 0x14}, bytes.Repeat([]byte{0x11}, 20)...)
	p2pkh = append(p2pkh, 0x88, 0xac)
	cb := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevIdx: 0xffffffff, Script: []byte{0x01, 0x07}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 10_000 * 1e8, PkScript: p2pkh}},
	}
	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: cb.TxHash(), PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 9_999 * 1e8, PkScript: p2pkh}},
	}
	hdr := primitives.BlockHeader{
		Version:    1,
		MerkleRoot: wire.BlockMerkleRoot([]*wire.Tx{cb, spend}),
		Timestamp:  1747000000,
		Bits:       0x1e0ffff0,
	}
	var block bytes.Buffer
	h80 := hdr.EncodeWire80()
	block.Write(h80[:])
	_ = wire.WriteCompactSize(&block, 2)
	for _, tx := range []*wire.Tx{cb, spend} {
		b, err := tx.Serialize()
		if err != nil {
			t.Fatal(err)
		}
		block.Write(b)
	}
	rs, err := store.OpenRawBlockStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(h80[:]), block.Bytes()); err != nil {
		t.Fatal(err)
	}
	best := pow.BlockHashHex(h80[:])
	return &memJournal{tip: 0, best: best, gen: best, count: 1, hdrs: [][]byte{append([]byte(nil), h80[:]...)}}, rs
}

func TestGetBlockVerbosity3AddsPrevoutAndFee(t *testing.T) {
	j, rs := testOnlyVerbosity3Block(t)
	res, code, msg := execGetBlock(j, rs, nil, "main", nil, []json.RawMessage{json.RawMessage(`0`), json.RawMessage(`3`)})
	if code != 0 {
		t.Fatalf("getblock 3: %d %s", code, msg)
	}
	b, _ := json.Marshal(res)
	var out struct {
		Size int `json:"size"`
		Time int64
		Tx   []struct {
			Fee *float64 `json:"fee"`
			Vin []struct {
				Coinbase string `json:"coinbase"`
				Prevout  *struct {
					Generated    bool    `json:"generated"`
					Height       int64   `json:"height"`
					Value        float64 `json:"value"`
					ScriptPubKey struct {
						Addresses []string `json:"addresses"`
					} `json:"scriptPubKey"`
				} `json:"prevout"`
			} `json:"vin"`
			Vout []struct {
				ScriptPubKey struct {
					Addresses []string `json:"addresses"`
				} `json:"scriptPubKey"`
			} `json:"vout"`
		} `json:"tx"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Tx) != 2 || out.Size == 0 {
		t.Fatalf("tx=%d size=%d", len(out.Tx), out.Size)
	}
	if out.Tx[0].Vin[0].Coinbase == "" || out.Tx[0].Fee != nil {
		t.Fatalf("coinbase vin %#v fee %v", out.Tx[0].Vin[0], out.Tx[0].Fee)
	}
	if len(out.Tx[0].Vout[0].ScriptPubKey.Addresses) != 1 {
		t.Fatalf("coinbase payout address missing: %#v", out.Tx[0].Vout[0].ScriptPubKey)
	}
	pv := out.Tx[1].Vin[0].Prevout
	if pv == nil || !pv.Generated || pv.Height != 0 || pv.Value != 10_000 || len(pv.ScriptPubKey.Addresses) != 1 {
		t.Fatalf("prevout %#v", pv)
	}
	if out.Tx[1].Fee == nil || *out.Tx[1].Fee != 1 {
		t.Fatalf("fee %v want 1", out.Tx[1].Fee)
	}
}

func TestGetBlockAcceptsCoreBooleanVerbose(t *testing.T) {
	j, rs := testOnlyVerbosity3Block(t)
	res, code, msg := execGetBlock(j, rs, nil, "main", nil, []json.RawMessage{json.RawMessage(`0`), json.RawMessage(`true`)})
	if code != 0 {
		t.Fatalf("getblock true: %d %s", code, msg)
	}
	if _, ok := res.(map[string]interface{})["tx"].([]string); !ok {
		t.Fatalf("verbose=true should list txids, got %T", res.(map[string]interface{})["tx"])
	}
	res, code, msg = execGetBlock(j, rs, nil, "main", nil, []json.RawMessage{json.RawMessage(`0`), json.RawMessage(`false`)})
	if code != 0 {
		t.Fatalf("getblock false: %d %s", code, msg)
	}
	if _, ok := res.(string); !ok {
		t.Fatalf("verbose=false should be hex, got %T", res)
	}
	if _, code, _ := execGetBlock(j, rs, nil, "main", nil, []json.RawMessage{json.RawMessage(`0`), json.RawMessage(`4`)}); code != -8 {
		t.Fatalf("verbosity 4 code=%d want -8", code)
	}
}
