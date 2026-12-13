// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package wallet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/store"
)

// Test-only fixture: synthetic txids stand in for real wallet coins. After a
// restart the wallet has no in-memory undo, and a header rewind to 6448812
// used to empty the whole owned index, including coins mined at 6434354 that
// no disconnected block could have touched.
func TestDisconnectWithoutUndoKeepsCoinsBelowRewind(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	script := w.P2PKHScript()
	const old = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const above = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{
		{TxID: old, Vout: 0, Value: 10_000_000, Height: 6_434_354, PkScript: append([]byte(nil), script...)},
		{TxID: above, Vout: 1, Value: 5, Height: 6_448_900, PkScript: append([]byte(nil), script...)},
	}); err != nil {
		t.Fatal(err)
	}
	w.SeedScannedTx([]ScannedTx{
		{TxID: above, Category: "receive", Address: w.DefaultAddress(), AmountKoinu: 5, Vout: 1, BlockHeight: 6_448_900},
	})

	if err := w.DisconnectBlocksAbove(6_448_812); err != nil {
		t.Fatal(err)
	}
	rows := w.OwnedUTXORows()
	if len(rows) != 1 || rows[0].TxID != old {
		t.Fatalf("owned after rewind %#v want only the coin mined below the rewind", rows)
	}
	if !w.OwnedIndexSeeded() {
		t.Fatal("no wallet send above the rewind: nothing to restore, no new chainstate walk needed")
	}
}

// Test-only fixture: a wallet send in a disconnected block may have spent an
// owned coin, and without undo only a chainstate walk can put it back.
func TestDisconnectWithoutUndoRequestsWalkAfterSend(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.SeedOwnedCoinsFromUtxoRows(nil); err != nil {
		t.Fatal(err)
	}
	w.SeedScannedTx([]ScannedTx{
		{TxID: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", Category: "send", Address: w.DefaultAddress(), AmountKoinu: -7, BlockHeight: 120},
	})
	if err := w.DisconnectBlocksAbove(100); err != nil {
		t.Fatal(err)
	}
	if w.OwnedIndexSeeded() {
		t.Fatal("a send above the rewind must queue a chainstate walk")
	}
}

// Test-only fixture: history lives in wallet.db, not in wallet.json rows. A send
// recorded there above the rewind must still queue a chainstate walk.
func TestDisconnectWithoutUndoSeesSendInTxDB(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.SeedOwnedCoinsFromUtxoRows(nil); err != nil {
		t.Fatal(err)
	}
	if err := w.persistScannedMergeToDBThrough(120, 120, []ScannedTx{
		{TxID: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", Category: "send", Address: w.DefaultAddress(), AmountKoinu: -7, BlockHeight: 120},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.DisconnectBlocksAbove(100); err != nil {
		t.Fatal(err)
	}
	if w.OwnedIndexSeeded() {
		t.Fatal("a wallet.db send above the rewind must queue a chainstate walk")
	}
}

// Test-only fixture: opening a wallet from an older build keeps the owned index.
func TestKeepExistingHistoryKeepsOwnedIndex(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	script := w.P2PKHScript()
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{
		{TxID: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Vout: 0, Value: 1, Height: 50, PkScript: append([]byte(nil), script...)},
	}); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.historyScanVerified = false
	w.mu.Unlock()
	if err := w.KeepExistingHistory(); err != nil {
		t.Fatal(err)
	}
	if !w.OwnedIndexSeeded() {
		t.Fatal("version upgrade must keep the owned index")
	}
	if n := len(w.OwnedUTXORows()); n != 1 {
		t.Fatalf("owned coins %d want 1", n)
	}
}

// Test-only fixture: a wallet.json written by a build before the current seed generation
// is marked seeded but may hold an index the old rewind emptied.
func TestOwnedSeedFromOlderGenerationWalksAgain(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wallet.json")
	w, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.SeedOwnedCoinsFromUtxoRows(nil); err != nil {
		t.Fatal(err)
	}
	w.Close()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["owned_index_seeded"] != true || m["owned_index_seed_gen"] != float64(ownedIndexSeedGen) {
		t.Fatalf("seed marker on disk %v / %v", m["owned_index_seeded"], m["owned_index_seed_gen"])
	}
	delete(m, "owned_index_seed_gen")
	b, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}

	w, err = LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if w.OwnedIndexSeeded() {
		t.Fatal("older seed generation must walk chainstate once more")
	}
}
