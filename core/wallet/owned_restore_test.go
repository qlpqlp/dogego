// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package wallet

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/consensus"
	"dogego/store"
)

// Test-only fixture: synthetic txids and a hand-filled UtxoCache stand in for
// chainstate. A wallet saved before the owned index had history in wallet.db, a
// cursor at tip and no owned_coins, so its balance read zero.
func TestRestoreOwnedFromHistoryRefillsEmptyIndex(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	script := w.P2PKHScript()
	addr := w.DefaultAddress()
	const spent = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const live = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const above = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	w.SeedScannedTx([]ScannedTx{
		{TxID: spent, Category: "receive", Address: addr, AmountKoinu: 10, Vout: 1, BlockHeight: 5},
		{TxID: live, Category: "receive", Address: addr, AmountKoinu: 20, Vout: 0, BlockHeight: 6},
		{TxID: above, Category: "receive", Address: addr, AmountKoinu: 30, Vout: 0, BlockHeight: 50},
	})
	var liveHash [32]byte
	if err := consensus.DecodeDisplayTxid(live, &liveHash); err != nil {
		t.Fatal(err)
	}
	utxo := store.NewUtxoCache()
	utxo.AddUtxoForTest(store.UtxoOutpointKey(liveHash, 0), store.UtxoEntry{Value: 20, Height: 6, PkScript: script})
	utxo.SetTipHeightForTest(20)

	n, err := w.RestoreOwnedFromHistory(utxo, p.PubkeyHashAddrID, p.ScriptHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("restored %d want 2 (live coin and coin above chainstate tip)", n)
	}
	if n, _ := w.RestoreOwnedFromHistory(utxo, p.PubkeyHashAddrID, p.ScriptHashAddrID); n != 0 {
		t.Fatalf("second restore added %d want 0", n)
	}
	if w.OwnedIndexSeeded() {
		t.Fatal("history restore is not a chainstate walk")
	}
	w.Close()

	w, err = LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	got := map[string]int64{}
	for _, r := range w.OwnedUTXORows() {
		got[r.TxID] = r.Value
	}
	if got[live] != 20 || got[above] != 30 || len(got) != 2 {
		t.Fatalf("owned after reload %#v", got)
	}
}

func TestSeedOwnedCoinsMergesAndPersistsMarker(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	script := w.P2PKHScript()
	const first = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const second = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: first, Vout: 0, Value: 1, Height: 3, PkScript: append([]byte(nil), script...),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: second, Vout: 2, Value: 2, Height: 4, PkScript: append([]byte(nil), script...),
	}}); err != nil {
		t.Fatal(err)
	}
	if got := len(w.OwnedUTXORows()); got != 2 {
		t.Fatalf("owned=%d want 2: a seed must merge into a non-empty index", got)
	}
	w.Close()
	w, err = LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if !w.OwnedIndexSeeded() {
		t.Fatal("seed marker lost on reload; every start would walk chainstate again")
	}
	if got := len(w.OwnedUTXORows()); got != 2 {
		t.Fatalf("owned after reload=%d want 2", got)
	}
}
