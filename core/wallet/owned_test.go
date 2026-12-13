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

func TestOwnedIndexConnectAndDisconnect(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	script := w.P2PKHScript()
	if len(script) == 0 {
		t.Fatal("missing p2pkh script")
	}
	const txid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	rows := []store.UtxoDumpRow{{
		TxID: txid, Vout: 0, Value: 50_000_000_000, Height: 1,
		PkScript: append([]byte(nil), script...),
	}}
	if err := w.SeedOwnedCoinsFromUtxoRows(rows); err != nil {
		t.Fatal(err)
	}
	if got := len(w.OwnedUTXORows()); got != 1 {
		t.Fatalf("owned=%d want 1", got)
	}
	w.SeedScannedTx([]ScannedTx{{
		TxID: txid, Category: "receive", Address: w.DefaultAddress(),
		AmountKoinu: rows[0].Value, Vout: 0, BlockHeight: 1,
	}})
	var hash [32]byte
	if err := consensus.DecodeDisplayTxid(txid, &hash); err != nil {
		t.Fatal(err)
	}
	key := walletOutpointKey(hash, 0)
	w.mu.Lock()
	w.ownedUndo = map[int64]OwnedBlockUndo{
		1: {Created: [][36]byte{key}, Spent: map[[36]byte]OwnedCoin{}},
	}
	w.mu.Unlock()
	if err := w.DisconnectBlocksAbove(0); err != nil {
		t.Fatal(err)
	}
	if got := len(w.OwnedUTXORows()); got != 0 {
		t.Fatalf("after disconnect owned=%d want 0", got)
	}
	if got := w.MaxScannedBlockHeight(); got > 0 {
		t.Fatalf("history height=%d want <=0 after disconnect", got)
	}
	w.CloseTxDB()
}

func TestCloneOwnedWalletCoinsForIncrementalScan(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	if w.cloneOwnedWalletCoins() != nil {
		t.Fatal("empty wallet must not seed a scan UTXO map")
	}
	script := w.P2PKHScript()
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{{
		TxID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Vout: 1, Value: 12_345, Height: 99, PkScript: append([]byte(nil), script...),
	}}); err != nil {
		t.Fatal(err)
	}
	got := w.cloneOwnedWalletCoins()
	if len(got) != 1 {
		t.Fatalf("cloned owned=%d want 1", len(got))
	}
	for _, c := range got {
		if c.value != 12_345 || c.height != 99 {
			t.Fatalf("cloned coin=%+v", c)
		}
		if len(c.script) == 0 {
			t.Fatal("cloned script empty")
		}
	}
}

func TestDropOwnedMissingFromChainstate(t *testing.T) {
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
	const spent = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const live = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const above = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{
		{TxID: spent, Vout: 1, Value: 10, Height: 5, PkScript: append([]byte(nil), script...)},
		{TxID: live, Vout: 0, Value: 20, Height: 6, PkScript: append([]byte(nil), script...)},
		{TxID: above, Vout: 0, Value: 30, Height: 50, PkScript: append([]byte(nil), script...)},
	}); err != nil {
		t.Fatal(err)
	}
	var liveHash [32]byte
	if err := consensus.DecodeDisplayTxid(live, &liveHash); err != nil {
		t.Fatal(err)
	}
	utxo := store.NewUtxoCache()
	utxo.AddUtxoForTest(store.UtxoOutpointKey(liveHash, 0), store.UtxoEntry{Value: 20, Height: 6, PkScript: script})
	utxo.SetTipHeightForTest(20)
	n, err := w.DropOwnedMissingFromChainstate(utxo)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("dropped %d want 1", n)
	}
	got := map[string]int64{}
	for _, r := range w.OwnedUTXORows() {
		got[r.TxID] = r.Value
	}
	if _, ok := got[spent]; ok {
		t.Fatal("spent coin still owned")
	}
	if got[live] != 20 || got[above] != 30 || len(got) != 2 {
		t.Fatalf("owned after drop %#v", got)
	}
}
