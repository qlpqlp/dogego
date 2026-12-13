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

// A rescan re-arms the chainstate coin walk, and the flag survives a restart so
// the walk still runs if the node stops mid-rescan.
func TestRescanRequestsChainstateRecheck(t *testing.T) {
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
	if !w.OwnedIndexSeeded() {
		t.Fatal("walk result did not mark the index seeded")
	}
	if err := w.RecheckOwnedAgainstChainstate(); err != nil {
		t.Fatal(err)
	}
	if w.OwnedIndexSeeded() {
		t.Fatal("rescan did not re-arm the chainstate walk")
	}
	w.Close()
	w2, err := LoadOrCreate(path, p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	if w2.OwnedIndexSeeded() {
		t.Fatal("re-armed walk was lost on reload")
	}
}

// The coins below are test-only fixtures: a coin the chainstate walk found
// below the rescan start stays owned while chainstate holds it unspent; one
// chainstate no longer has is not carried over.
func TestRescanKeepsCoinsChainstateStillHolds(t *testing.T) {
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
	const live = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const gone = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := w.SeedOwnedCoinsFromUtxoRows([]store.UtxoDumpRow{
		{TxID: live, Vout: 0, Value: 20, Height: 6, PkScript: append([]byte(nil), script...)},
		{TxID: gone, Vout: 1, Value: 10, Height: 5, PkScript: append([]byte(nil), script...)},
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
	w.SetChainstate(utxo)

	scanned := map[[36]byte]walletCoin{}
	got, err := w.addOwnedHeldByChainstate(scanned)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("kept %d coins want 1: %#v", len(got), got)
	}
	for k, c := range got {
		if c.value != 20 || k != walletOutpointKey(liveHash, 0) {
			t.Fatalf("kept wrong coin %x value %d", k, c.value)
		}
	}
	if err := w.replaceOwnedFromScanForce(got); err != nil {
		t.Fatal(err)
	}
	rows := w.OwnedUTXORows()
	if len(rows) != 1 || rows[0].TxID != live {
		t.Fatalf("owned after rescan %#v", rows)
	}
}
