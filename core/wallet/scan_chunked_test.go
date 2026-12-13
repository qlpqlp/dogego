// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// testOnlyBlockRaw builds a test-only block body (header plus the given transactions)
// for scan fixtures. Not a product path: live bodies come from validated P2P data.
func testOnlyBlockRaw(t *testing.T, h80 []byte, txs []*wire.Tx) []byte {
	t.Helper()
	hdr := append([]byte(nil), h80...)
	root := wire.BlockMerkleRoot(txs)
	copy(hdr[36:68], root[:])
	buf := append([]byte(nil), hdr...)
	buf = append(buf, byte(len(txs)))
	for _, tx := range txs {
		raw, err := tx.Serialize()
		if err != nil {
			t.Fatal(err)
		}
		buf = append(buf, raw...)
	}
	return buf
}

func testOnlyCoinbase(seq uint32) *wire.Tx {
	return &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevIdx: 0xffffffff, Script: []byte{2, byte(seq)}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 50e8, PkScript: []byte{0x51}}},
	}
}

// TestChunkedScanCarriesOwnedCoinsAcrossChunks covers the catch-up path where a wallet
// output is funded in one scan chunk and spent in the next. The send is only detected
// if the chunk loop keeps its UTXO map instead of reseeding it per chunk.
func TestChunkedScanCarriesOwnedCoinsAcrossChunks(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	pk := w.P2PKHScript()
	if len(pk) == 0 {
		t.Fatal("no p2pkh script")
	}

	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesis := testOnlyBlockRaw(t, g80[:], []*wire.Tx{testOnlyCoinbase(0)})
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesis[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(pow.BlockHashLE(genesis[:80]), genesis); err != nil {
		t.Fatal(err)
	}

	fund := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{7}, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1_000_000, PkScript: pk}},
	}
	fundHash := fund.TxHash()
	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: fundHash, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 900_000, PkScript: []byte{0x51}}},
	}

	prevID := pow.BlockHashLE(genesis[:80])
	blocks := [][]*wire.Tx{
		{testOnlyCoinbase(1), fund},
		{testOnlyCoinbase(2), spend},
	}
	for i, txs := range blocks {
		prevHdr, err := j.ReadHeaderAt(int64(i))
		if err != nil {
			t.Fatal(err)
		}
		hdr := append([]byte(nil), prevHdr...)
		copy(hdr[4:36], prevID[:])
		hdr[76] ^= byte(i + 1)
		body := testOnlyBlockRaw(t, hdr, txs)
		if err := j.AppendHeaders([][]byte{body[:80]}); err != nil {
			t.Fatal(err)
		}
		id := pow.BlockHashLE(body[:80])
		if err := raw.Put(id, body); err != nil {
			t.Fatal(err)
		}
		prevID = id
	}

	tracked := w.TrackedScripts()
	st := newScanState(tracked, p.PubkeyHashAddrID, p.ScriptHashAddrID, nil)
	recv, err := scanBlocksWithState(j, raw, st, 1, 1, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(recv) != 1 || recv[0].Category != "receive" || recv[0].AmountKoinu != 1_000_000 {
		t.Fatalf("chunk 1 rows %#v want one receive of 1000000", recv)
	}
	sent, err := scanBlocksWithState(j, raw, st, 2, 2, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].Category != "send" {
		t.Fatalf("chunk 2 rows %#v want one send carried from the previous chunk", sent)
	}

	// A single-pass scan over both heights must agree with the chunked run.
	single, err := scanBlocksRangeTo(j, raw, tracked, p.PubkeyHashAddrID, p.ScriptHashAddrID, 1, 2, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(single) != 2 || single[0].Category != "receive" || single[1].Category != "send" {
		t.Fatalf("single-pass rows %#v want receive then send", single)
	}
	if single[1].TxID != sent[0].TxID || single[1].AmountKoinu != sent[0].AmountKoinu {
		t.Fatalf("chunked send %#v disagrees with single-pass %#v", sent[0], single[1])
	}
}

// TestRescanPersistsOwnedCoin checks that a block scan records the wallet UTXO
// itself. The coin must show up without a separate walk of global chainstate.
func TestRescanPersistsOwnedCoin(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	pk := w.P2PKHScript()
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesis := testOnlyBlockRaw(t, g80[:], []*wire.Tx{testOnlyCoinbase(0)})
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesis[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(pow.BlockHashLE(genesis[:80]), genesis); err != nil {
		t.Fatal(err)
	}
	fund := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{9}, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 2_500_000, PkScript: pk}},
	}
	prevID := pow.BlockHashLE(genesis[:80])
	prevHdr, err := j.ReadHeaderAt(0)
	if err != nil {
		t.Fatal(err)
	}
	hdr := append([]byte(nil), prevHdr...)
	copy(hdr[4:36], prevID[:])
	hdr[76] ^= 3
	body := testOnlyBlockRaw(t, hdr, []*wire.Tx{testOnlyCoinbase(1), fund})
	if err := j.AppendHeaders([][]byte{body[:80]}); err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(pow.BlockHashLE(body[:80]), body); err != nil {
		t.Fatal(err)
	}
	if err := w.RescanBlocksThrough(j, raw, p.PubkeyHashAddrID, p.ScriptHashAddrID, 1, 1, nil); err != nil {
		t.Fatal(err)
	}
	if !w.HasOwnedCoins() {
		t.Fatal("rescan left the wallet with no owned coin")
	}
	rows := w.OwnedUTXORows()
	if len(rows) != 1 || rows[0].Value != 2_500_000 || rows[0].Height != 1 {
		t.Fatalf("owned rows %#v", rows)
	}
}

// TestIncrementalRescanPersistsSpend is the import/catch-up failure mode: the
// wallet already has the funded output, a later block spends it, and the balance
// list must drop that output instead of keeping the old coin beside the new history row.
func TestIncrementalRescanPersistsSpend(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	pk := w.P2PKHScript()
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesis := testOnlyBlockRaw(t, g80[:], []*wire.Tx{testOnlyCoinbase(0)})
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesis[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(pow.BlockHashLE(genesis[:80]), genesis); err != nil {
		t.Fatal(err)
	}
	fund := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{4}, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1_000_000, PkScript: pk}},
	}
	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: fund.TxHash(), PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 900_000, PkScript: pk}},
	}
	prevID := pow.BlockHashLE(genesis[:80])
	for i, txs := range [][]*wire.Tx{
		{testOnlyCoinbase(1), fund},
		{testOnlyCoinbase(2), spend},
	} {
		prevHdr, err := j.ReadHeaderAt(int64(i))
		if err != nil {
			t.Fatal(err)
		}
		hdr := append([]byte(nil), prevHdr...)
		copy(hdr[4:36], prevID[:])
		hdr[76] ^= byte(i + 1)
		body := testOnlyBlockRaw(t, hdr, txs)
		if err := j.AppendHeaders([][]byte{body[:80]}); err != nil {
			t.Fatal(err)
		}
		id := pow.BlockHashLE(body[:80])
		if err := raw.Put(id, body); err != nil {
			t.Fatal(err)
		}
		prevID = id
	}
	if err := w.RescanBlocksThrough(j, raw, p.PubkeyHashAddrID, p.ScriptHashAddrID, 1, 1, nil); err != nil {
		t.Fatal(err)
	}
	if rows := w.OwnedUTXORows(); len(rows) != 1 || rows[0].Value != 1_000_000 {
		t.Fatalf("funded owned %#v", rows)
	}
	if err := w.RescanBlocksThrough(j, raw, p.PubkeyHashAddrID, p.ScriptHashAddrID, 2, 2, nil); err != nil {
		t.Fatal(err)
	}
	rows := w.OwnedUTXORows()
	if len(rows) != 1 || rows[0].Value != 900_000 || rows[0].Height != 2 {
		t.Fatalf("spent parent still in balance: %#v", rows)
	}
}

// TestRescanBundledAppendOrderIsNotHeightOrder stores test-only fixture bodies
// in blk*.dat out of height order, as parallel download and hole refill do.
// The scan must read each height by its header hash, not by record count.
func TestRescanBundledAppendOrderIsNotHeightOrder(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	pk := w.P2PKHScript()
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesis := testOnlyBlockRaw(t, g80[:], []*wire.Tx{testOnlyCoinbase(0)})
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesis[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(pow.BlockHashLE(genesis[:80]), genesis); err != nil {
		t.Fatal(err)
	}
	values := []int64{1_000_000, 2_000_000, 3_000_000}
	prevID := pow.BlockHashLE(genesis[:80])
	type stored struct {
		id   [32]byte
		body []byte
	}
	var bodies []stored
	for i, v := range values {
		prevHdr, err := j.ReadHeaderAt(int64(i))
		if err != nil {
			t.Fatal(err)
		}
		hdr := append([]byte(nil), prevHdr...)
		copy(hdr[4:36], prevID[:])
		hdr[76] ^= byte(i + 1)
		fund := &wire.Tx{
			Version: 1,
			Vin:     []wire.TxIn{{PrevHash: [32]byte{byte(20 + i)}, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
			Vout:    []wire.TxOut{{Value: v, PkScript: pk}},
		}
		body := testOnlyBlockRaw(t, hdr, []*wire.Tx{testOnlyCoinbase(uint32(i + 1)), fund})
		if err := j.AppendHeaders([][]byte{body[:80]}); err != nil {
			t.Fatal(err)
		}
		id := pow.BlockHashLE(body[:80])
		bodies = append(bodies, stored{id, body})
		prevID = id
	}
	for _, k := range []int{1, 0, 2} {
		if err := raw.Put(bodies[k].id, bodies[k].body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.RescanBlocksReplacingOwned(j, raw, p.PubkeyHashAddrID, p.ScriptHashAddrID, 1, 3, nil); err != nil {
		t.Fatal(err)
	}
	got := map[int64]int64{}
	for _, r := range w.ListScannedTx() {
		if r.Category == "receive" {
			got[r.BlockHeight] = r.AmountKoinu
		}
	}
	for i, v := range values {
		if got[int64(i+1)] != v {
			t.Fatalf("height %d receive %d want %d (rows %v)", i+1, got[int64(i+1)], v, got)
		}
	}
	if rows := w.OwnedUTXORows(); len(rows) != len(values) {
		t.Fatalf("owned rows %d want %d", len(rows), len(values))
	}
}

// TestKeepExistingHistoryOnUpgrade covers a wallet written before the verified
// flag existed. Opening it with a newer build must keep the row and the cursor.
func TestKeepExistingHistoryOnUpgrade(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.KeepExistingHistory(); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.historyScanVerified = false
	w.mu.Unlock()
	if err := w.persistScannedMergeToDBThrough(5, 5, []ScannedTx{{TxID: "aa", Category: "receive", AmountKoinu: 1, BlockHeight: 5}}, nil); err != nil {
		t.Fatal(err)
	}
	if h := w.MaxScannedBlockHeight(); h != 5 {
		t.Fatalf("cursor %d want 5", h)
	}
	if err := w.KeepExistingHistory(); err != nil {
		t.Fatal(err)
	}
	if h := w.MaxScannedBlockHeight(); h != 5 {
		t.Fatalf("cursor after upgrade %d want 5", h)
	}
	if n := len(w.ListScannedTx()); n != 1 {
		t.Fatalf("rows after upgrade %d want 1", n)
	}
	w.Close()
	w2, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	if err := w2.KeepExistingHistory(); err != nil {
		t.Fatal(err)
	}
	if n := len(w2.ListScannedTx()); n != 1 {
		t.Fatalf("rows after reopen %d want 1", n)
	}
}

// TestScanBlocksSkipsMissingBody keeps walking after a height whose body is
// missing so one hole cannot freeze wallet history (catch-up fail-forward).
func TestScanBlocksSkipsMissingBody(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	w, err := LoadOrCreate(filepath.Join(dir, "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	pk := w.P2PKHScript()
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesis := testOnlyBlockRaw(t, g80[:], []*wire.Tx{testOnlyCoinbase(0)})
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesis[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(pow.BlockHashLE(genesis[:80]), genesis); err != nil {
		t.Fatal(err)
	}

	prevID := pow.BlockHashLE(genesis[:80])
	for i, putBody := range []bool{false, true} {
		prevHdr, err := j.ReadHeaderAt(int64(i))
		if err != nil {
			t.Fatal(err)
		}
		hdr := append([]byte(nil), prevHdr...)
		copy(hdr[4:36], prevID[:])
		hdr[76] ^= byte(i + 1)
		txs := []*wire.Tx{testOnlyCoinbase(uint32(i + 1))}
		if putBody {
			txs = append(txs, &wire.Tx{
				Version: 1,
				Vin:     []wire.TxIn{{PrevHash: [32]byte{9}, PrevIdx: 0, Script: []byte{0x00}, Sequence: 0xffffffff}},
				Vout:    []wire.TxOut{{Value: 3_000_000, PkScript: pk}},
			})
		}
		body := testOnlyBlockRaw(t, hdr, txs)
		if err := j.AppendHeaders([][]byte{body[:80]}); err != nil {
			t.Fatal(err)
		}
		id := pow.BlockHashLE(body[:80])
		if putBody {
			if err := raw.Put(id, body); err != nil {
				t.Fatal(err)
			}
		}
		prevID = id
	}

	tracked := w.TrackedScripts()
	st := newScanState(tracked, p.PubkeyHashAddrID, p.ScriptHashAddrID, nil)
	got, err := scanBlocksWithState(j, raw, st, 1, 2, nil, nil, nil)
	if err != nil {
		t.Fatalf("missing body at height 1 must not abort the scan: %v", err)
	}
	if len(got) != 1 || got[0].Category != "receive" || got[0].AmountKoinu != 3_000_000 || got[0].BlockHeight != 2 {
		t.Fatalf("rows %#v want the receive in the later stored body", got)
	}
}
