// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"encoding/hex"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/mempool"
	"dogego/wire"
)

func TestLockedWalletKeepsChangeScripts(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	before := w.SpendScripts()
	if len(before) < 2 {
		t.Fatalf("unlocked scripts=%d, want receive and change", len(before))
	}
	if _, err := w.Encrypt("test-passphrase"); err != nil {
		t.Fatal(err)
	}
	if !w.HDPublicScriptsReady() {
		t.Fatal("locked HD wallet should keep public scripts")
	}
	after := w.SpendScripts()
	for _, s := range before {
		found := false
		for _, got := range after {
			if bytes.Equal(s, got) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("locked wallet dropped a script (%d bytes)", len(s))
		}
	}
	w.mu.Lock()
	w.hdPubScripts = nil
	w.hdSeed = nil
	w.mu.Unlock()
	if !w.HDPublicScriptsReady() {
		t.Fatal("locked wallet can still scan its public address")
	}
}

func TestAdoptChangeFromOwnTransaction(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	_, payload, err := chain.Base58CheckDecode(w.Address())
	if err != nil {
		t.Fatal(err)
	}
	var payHash, chgHash [20]byte
	payHash[0] = 1
	chgHash[0] = 2
	payScript := chain.P2PKHScriptFromPubKeyHash(payHash)
	chgScript := chain.P2PKHScriptFromPubKeyHash(chgHash)
	_ = payload
	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevIdx: 1, Sequence: 0xffffffff}},
		Vout: []wire.TxOut{
			{Value: 10_000_000, PkScript: payScript},
			{Value: 89_000_000, PkScript: chgScript},
		},
	}
	rawTx, err := spend.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	txid := mempool.TxIDDisplayHex(spend.TxHash())
	if err := w.RememberTxHex(txid, hex.EncodeToString(rawTx)); err != nil {
		t.Fatal(err)
	}
	payAddr := chain.ScriptPubKeyAddress(payScript, p.PubkeyHashAddrID, p.ScriptHashAddrID)
	w.mu.Lock()
	w.scannedTx = append(w.scannedTx, ScannedTx{
		TxID: txid, Category: "send", Address: payAddr, AmountKoinu: -10_000_000,
	})
	w.hdPubScripts = nil
	w.hdSeed = nil
	w.priv = nil
	w.encrypted = true
	w.mu.Unlock()
	if n := w.AdoptOwnChangeScripts(p.PubkeyHashAddrID, p.ScriptHashAddrID); n != 1 {
		t.Fatalf("adopted %d change scripts, want 1", n)
	}
	found := false
	for _, s := range w.SpendScripts() {
		if bytes.Equal(s, chgScript) {
			found = true
		}
		if bytes.Equal(s, payScript) {
			t.Fatal("payment script was tracked as change")
		}
	}
	if !found {
		t.Fatal("change script was not tracked")
	}
}

func TestHistoryRescanQueuesUntilCursorPasses(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	w.RequestHistoryRescan(50)
	if _, ok := w.TakeHistoryRescan(10); ok {
		t.Fatal("cursor behind the target must keep the rescan queued")
	}
	from, ok := w.TakeHistoryRescan(50)
	if !ok || from != 50 {
		t.Fatalf("take=%d ok=%v", from, ok)
	}
	if _, ok := w.TakeHistoryRescan(80); ok {
		t.Fatal("rescan request should be consumed once")
	}
}

func TestReplaceOwnedFromScanForceOverwrites(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	var oldKey, newKey [36]byte
	oldKey[0] = 1
	newKey[0] = 2
	if err := w.replaceOwnedFromScanForce(map[[36]byte]walletCoin{
		oldKey: {value: 10, script: []byte{0x51}, addr: "Dold", height: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.replaceOwnedFromScan(map[[36]byte]walletCoin{
		newKey: {value: 20, script: []byte{0x52}, addr: "Dnew", height: 2},
	}); err != nil {
		t.Fatal(err)
	}
	rows := w.OwnedUTXORows()
	if len(rows) != 1 || rows[0].Value != 10 {
		t.Fatalf("incremental scan overwrote owned coins: %#v", rows)
	}
	if err := w.replaceOwnedFromScanForce(nil); err != nil {
		t.Fatal(err)
	}
	if rows = w.OwnedUTXORows(); len(rows) != 1 || rows[0].Value != 10 {
		t.Fatalf("empty forced scan wiped owned coins: %#v", rows)
	}
	if err := w.replaceOwnedFromScanForce(map[[36]byte]walletCoin{
		newKey: {value: 20, script: []byte{0x52}, addr: "Dnew", height: 2},
	}); err != nil {
		t.Fatal(err)
	}
	rows = w.OwnedUTXORows()
	if len(rows) != 1 || rows[0].Value != 20 || len(rows[0].PkScript) != 1 || rows[0].PkScript[0] != 0x52 {
		t.Fatalf("forced rescan kept the old coin: %#v", rows)
	}
}
