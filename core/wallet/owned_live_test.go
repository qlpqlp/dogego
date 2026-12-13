// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/mempool"
	"dogego/store"
	"dogego/wire"
)

func TestIndexConnectedBlockRawAheadOfScanCursor(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	addr := w.Address()
	_, payload, err := chain.Base58CheckDecode(addr)
	if err != nil {
		t.Fatal(err)
	}
	spk := chain.P2PKHScriptFromPubKeyHash(payload)
	var prev [32]byte
	prev[0] = 0x42
	coinID := mempool.TxIDDisplayHex(prev)
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: coinID, Vout: 1, Value: 100_000_000, Height: 10, PkScript: spk,
	}}); err != nil {
		t.Fatal(err)
	}
	spend := &wire.Tx{
		Version: 1,
		Vin: []wire.TxIn{{
			PrevHash: prev,
			PrevIdx:  1,
			Sequence: 0xffffffff,
		}},
		Vout: []wire.TxOut{
			{Value: 10_000_000, PkScript: []byte{0x51}},
			{Value: 89_000_000, PkScript: spk},
		},
	}
	rawTx, err := spend.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	var hdr [80]byte
	blk, err := wire.SerializeBlockFromTxRaws(hdr, nil, [][]byte{rawTx})
	if err != nil {
		t.Fatal(err)
	}
	// Scan cursor is unset (-1). Height 50 is not the next history height.
	if err := w.IndexConnectedBlockRaw(blk, p.PubkeyHashAddrID, p.ScriptHashAddrID, 50); err != nil {
		t.Fatal(err)
	}
	rows := w.OwnedUTXORows()
	if len(rows) != 1 || rows[0].Value != 89_000_000 {
		t.Fatalf("owned after spend: %+v", rows)
	}
	if rows[0].TxID != mempool.TxIDDisplayHex(spend.TxHash()) {
		t.Fatalf("change txid %s", rows[0].TxID)
	}
	var sawSend bool
	for _, r := range w.ListScannedTx() {
		if r.Category == "send" && r.AmountKoinu == -10_000_000 && r.BlockHeight == 50 {
			sawSend = true
		}
	}
	if !sawSend {
		t.Fatalf("history missing send: %+v", w.ListScannedTx())
	}
}
