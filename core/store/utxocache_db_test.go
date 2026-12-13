// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cockroachdb/pebble"

	"dogego/pow"
	"dogego/wire"
)

// Test-only fixture: synthetic transactions exercise the chainstate control plane
// (dirty/fresh/spent bookkeeping, flush, reopen). They are not chain data.
func testChainTxs(t *testing.T, height int64, spend []wire.TxIn, outs int, longScript bool) []*wire.Tx {
	t.Helper()
	cb := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{}, PrevIdx: 0xffffffff, Script: []byte{byte(height), 0}}},
		Vout:    []wire.TxOut{{Value: 1_000_000 + height, PkScript: []byte{0x51, byte(height)}}},
	}
	txs := []*wire.Tx{cb}
	if len(spend) > 0 {
		tx := &wire.Tx{Version: 1, Vin: spend}
		for i := 0; i < outs; i++ {
			pk := []byte{0x76, 0xa9, byte(height), byte(i)}
			if longScript {
				pk = make([]byte, 70)
				pk[0] = 0x51
				pk[1] = byte(height)
				pk[2] = byte(i)
			}
			tx.Vout = append(tx.Vout, wire.TxOut{Value: int64(10*(i+1)) + height, PkScript: pk})
		}
		txs = append(txs, tx)
	}
	return txs
}

func sameUtxoView(t *testing.T, got, want *UtxoCache) {
	t.Helper()
	if got.TipHeight() != want.TipHeight() {
		t.Fatalf("tip %d want %d", got.TipHeight(), want.TipHeight())
	}
	if got.Count() != want.Count() {
		t.Fatalf("count %d want %d", got.Count(), want.Count())
	}
	if g, w := got.SerializedHash(), want.SerializedHash(); g != w {
		t.Fatalf("hash_serialized %s want %s", g, w)
	}
	gr, wr := got.DumpRows(), want.DumpRows()
	if len(gr) != len(wr) {
		t.Fatalf("rows %d want %d", len(gr), len(wr))
	}
	for i := range gr {
		if gr[i].TxID != wr[i].TxID || gr[i].Vout != wr[i].Vout || gr[i].Value != wr[i].Value ||
			gr[i].Height != wr[i].Height || string(gr[i].PkScript) != string(wr[i].PkScript) {
			t.Fatalf("row %d: %+v want %+v", i, gr[i], wr[i])
		}
	}
	gt, gk, gb := got.Stats()
	wt, wk, wb := want.Stats()
	if gt != wt || gk != wk || gb != wb {
		t.Fatalf("stats (%d %d %d) want (%d %d %d)", gt, gk, gb, wt, wk, wb)
	}
}

func TestUtxoChainstateDifferentialWithFlushes(t *testing.T) {
	root := t.TempDir()
	disk, quarantined, err := OpenUtxoCache(root, 1) // 1-byte budget: flush after every block
	if err != nil {
		t.Fatal(err)
	}
	if quarantined {
		t.Fatal("fresh chainstate reported quarantined")
	}
	defer disk.Close()
	ref := NewUtxoCache()

	var prev []*wire.Tx
	for h := int64(0); h < 40; h++ {
		var spend []wire.TxIn
		if h > 0 {
			// Spend the previous coinbase plus one output of the previous spend tx:
			// mixes disk coins (flushed last block) with fresh ones.
			spend = append(spend, wire.TxIn{PrevHash: prev[0].TxHash(), PrevIdx: 0})
			if len(prev) > 1 && len(prev[1].Vout) > 1 {
				spend = append(spend, wire.TxIn{PrevHash: prev[1].TxHash(), PrevIdx: 1})
			}
		}
		txs := testChainTxs(t, h, spend, 3, h%7 == 0)
		if err := disk.ApplyParsedTxs(txs, h); err != nil {
			t.Fatalf("disk apply %d: %v", h, err)
		}
		if err := ref.ApplyParsedTxs(txs, h); err != nil {
			t.Fatalf("ref apply %d: %v", h, err)
		}
		prev = txs
		if disk.FlushedTipHeight() != h {
			t.Fatalf("height %d: flushed tip %d (budget flush did not run)", h, disk.FlushedTipHeight())
		}
		if disk.ApproxMemoryBytes() != 0 {
			t.Fatalf("height %d: working set %d bytes after flush", h, disk.ApproxMemoryBytes())
		}
	}
	sameUtxoView(t, disk, ref)

	// Lookups through disk.
	h, cb, val, pk, ok := disk.UnspentEntry(prev[1].TxHash(), 2)
	if !ok || h != 39 || cb || val != prev[1].Vout[2].Value || string(pk) != string(prev[1].Vout[2].PkScript) {
		t.Fatalf("UnspentEntry on disk coin: ok=%v h=%d cb=%v val=%d", ok, h, cb, val)
	}
	if _, ok := disk.LookupOutpoint(prev[0].TxHash(), 5); ok {
		t.Fatal("missing vout reported present")
	}
	if hh, ok := disk.UnspentHeight(prev[0].TxHash(), 0); !ok || hh != 39 {
		t.Fatalf("UnspentHeight %d ok=%v", hh, ok)
	}

	// Wallet-style scans see disk coins.
	set := map[string]struct{}{string(prev[1].Vout[0].PkScript): {}}
	if rows := disk.FilterRowsByScriptSet(set, 0); len(rows) != 1 {
		t.Fatalf("FilterRowsByScriptSet rows %d want 1", len(rows))
	}
	if total, n := disk.SumRowsMatching(func(pk []byte) bool { return len(pk) == 2 && pk[0] == 0x51 }); n == 0 || total == 0 {
		t.Fatalf("SumRowsMatching found nothing (%d, %d)", total, n)
	}

	// Reopen: everything must come back from Pebble alone.
	if err := disk.Close(); err != nil {
		t.Fatal(err)
	}
	re, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	sameUtxoView(t, re, ref)
	if tip, n, err := ReadUtxoSnapshotTipAndCount(UtxoSnapshotPath(root)); err != nil || tip != 39 || int(n) != ref.Count() {
		t.Fatalf("sidecar tip/count = %d/%d (%v) want 39/%d", tip, n, err, ref.Count())
	}

	// Large budget: dirty set stays in RAM until an explicit flush, view identical.
	for h := int64(40); h < 60; h++ {
		spend := []wire.TxIn{{PrevHash: prev[0].TxHash(), PrevIdx: 0}, {PrevHash: prev[1].TxHash(), PrevIdx: 0}}
		txs := testChainTxs(t, h, spend, 2, false)
		if err := re.ApplyParsedTxs(txs, h); err != nil {
			t.Fatal(err)
		}
		if err := ref.ApplyParsedTxs(txs, h); err != nil {
			t.Fatal(err)
		}
		prev = txs
	}
	if re.FlushedTipHeight() != 39 {
		t.Fatalf("flushed tip moved to %d under a large budget", re.FlushedTipHeight())
	}
	sameUtxoView(t, re, ref)
	if err := re.Flush(); err != nil {
		t.Fatal(err)
	}
	if re.FlushedTipHeight() != 59 {
		t.Fatalf("flushed tip %d want 59", re.FlushedTipHeight())
	}
	sameUtxoView(t, re, ref)

	// Reset wipes disk and RAM.
	re.Reset()
	if re.TipHeight() != -1 || re.Count() != 0 || len(re.DumpRows()) != 0 {
		t.Fatalf("reset left tip %d count %d", re.TipHeight(), re.Count())
	}
	if tip, _, _ := ReadUtxoSnapshotTipAndCount(UtxoSnapshotPath(root)); tip != -1 {
		t.Fatalf("sidecar tip after reset %d", tip)
	}
}

func TestUtxoChainstateImportsLegacySnapshot(t *testing.T) {
	root := t.TempDir()
	ref := NewUtxoCache()
	var prev []*wire.Tx
	for h := int64(0); h < 12; h++ {
		var spend []wire.TxIn
		if h > 0 {
			spend = []wire.TxIn{{PrevHash: prev[0].TxHash(), PrevIdx: 0}}
		}
		txs := testChainTxs(t, h, spend, 2, h%3 == 0)
		if err := ref.ApplyParsedTxs(txs, h); err != nil {
			t.Fatal(err)
		}
		prev = txs
	}
	legacy := UtxoSnapshotPath(root)
	if err := ref.SaveSnapshot(legacy); err != nil {
		t.Fatal(err)
	}
	disk, _, err := OpenUtxoCache(root, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	n, err := disk.ImportLegacySnapshot(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if int(n) != ref.Count() {
		t.Fatalf("imported %d want %d", n, ref.Count())
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy utxo.cache still present after import (%v)", err)
	}
	sameUtxoView(t, disk, ref)
	// SaveSnapshot on a disk-backed cache flushes instead of recreating utxo.cache.
	if err := disk.SaveSnapshot(legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("SaveSnapshot recreated the legacy file for a disk-backed cache")
	}
	if tip, err := ReadUtxoSnapshotDiskTip(legacy); err != nil || tip != 11 {
		t.Fatalf("disk tip via sidecar %d (%v)", tip, err)
	}
}

// TestUtxoChainstateRecoversInterruptedFlush simulates a crash between the pending
// marker and the final batch: disk holds a mix of old and new state and must be
// repaired by re-applying the stored bodies of the pending range.
func TestUtxoChainstateRecoversInterruptedFlush(t *testing.T) {
	const chainLen = 10
	dir := t.TempDir()
	blockRaw, hash := TestMinimalBlock()
	j, err := OpenHeaderJournal(filepath.Join(dir, "headers.bin"), blockRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Put(hash, blockRaw); err != nil {
		t.Fatal(err)
	}
	prevID := hash
	for h := int64(1); h < chainLen; h++ {
		prevHdr, _ := j.ReadHeaderAt(h - 1)
		hdr := append([]byte(nil), prevHdr...)
		copy(hdr[4:36], prevID[:])
		hdr[76] ^= byte(h)
		body := MakeTestBlockRaw(t, hdr)
		stored := append([]byte(nil), body[:80]...)
		id := pow.BlockHashLE(stored)
		if err := j.AppendHeaders([][]byte{stored}); err != nil {
			t.Fatal(err)
		}
		if err := raw.Put(id, body); err != nil {
			t.Fatal(err)
		}
		prevID = id
	}
	ref := NewUtxoCache()
	if err := ref.RebuildFromChain(j, raw, 0, chainLen-1); err != nil {
		t.Fatal(err)
	}

	disk, _, err := OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.CatchUpFromChain(j, raw, 4); err != nil {
		t.Fatal(err)
	}
	if err := disk.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := disk.CatchUpFromChain(j, raw, chainLen-1); err != nil {
		t.Fatal(err)
	}
	// Write only part of the dirty set plus the pending marker, as an interrupted
	// multi-batch flush would, then drop the in-memory state (crash).
	disk.mu.Lock()
	d := disk.db
	pm, _ := json.Marshal(struct{ From, To int64 }{4, chainLen - 1})
	if err := d.db.Set(utxoMetaPending, pm, pebble.Sync); err != nil {
		t.Fatal(err)
	}
	wrote := 0
	for k, c := range disk.coins {
		if !c.dirty() || wrote >= 2 {
			continue
		}
		if c.spent() {
			_ = d.db.Delete(utxoCoinKey(k), pebble.NoSync)
		} else {
			var scratch [utxoInlineScript]byte
			v := encodeUtxoCoinValue(nil, c.value, c.height, c.coinbase(), disk.pkScriptLocked(k, &c, &scratch, false))
			_ = d.db.Set(utxoCoinKey(k), v, pebble.NoSync)
		}
		wrote++
	}
	disk.coins = make(map[[36]byte]utxoCoin)
	disk.mu.Unlock()
	_ = d.close()
	disk.db = nil

	re, _, err := OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	from, to, ok := re.PendingReplayRange()
	if !ok || from != 4 || to != chainLen-1 {
		t.Fatalf("pending range (%d,%d,%v) want (4,%d,true)", from, to, ok, chainLen-1)
	}
	if re.TipHeight() != 4 {
		t.Fatalf("tip before recovery %d want 4", re.TipHeight())
	}
	if err := re.ReplayPendingRange(j, raw); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := re.PendingReplayRange(); ok {
		t.Fatal("pending marker survived recovery")
	}
	sameUtxoView(t, re, ref)
	if got, want := re.SerializedHashAtTip(j), ref.SerializedHashAtTip(j); got != want {
		t.Fatalf("hash after recovery %s want %s", got, want)
	}
}

func TestUtxoChainstateKeyEncodingRoundTrip(t *testing.T) {
	var k [36]byte
	for i := range k {
		k[i] = byte(i * 7)
	}
	binary.LittleEndian.PutUint32(k[32:], 300)
	kb := utxoCoinKey(k)
	if len(kb) != 37 || kb[0] != utxoKeyCoinPrefix || string(kb[1:]) != string(k[:]) {
		t.Fatalf("bad coin key %x", kb)
	}
	v := encodeUtxoCoinValue(nil, -5, 123456, true, []byte{1, 2, 3})
	e, ok := decodeUtxoCoinValue(v)
	if !ok || e.Value != -5 || e.Height != 123456 || !e.Coinbase || string(e.PkScript) != "\x01\x02\x03" {
		t.Fatalf("round trip %+v ok=%v", e, ok)
	}
	if _, ok := decodeUtxoCoinValue(v[:5]); ok {
		t.Fatal("short value decoded")
	}
}

func TestUtxoCoinsBudgetCarvesPebbleOutOfTotal(t *testing.T) {
	total := int64(2260) << 20
	coins := utxoCoinsBudgetBytes(total)
	pebble := utxoBlockCacheBytes(total)
	if coins+pebble > total {
		t.Fatalf("coins %d + pebble %d > total %d", coins, pebble, total)
	}
	if coins < 256<<20 {
		t.Fatalf("coins budget %d too small", coins)
	}
	if utxoCoinsBudgetBytes(1) != 1 {
		t.Fatal("tiny budgets must stay intact for tests")
	}
	disk, _, err := OpenUtxoCache(t.TempDir(), total)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if disk.BudgetBytes() != coins {
		t.Fatalf("opened budget %d want %d", disk.BudgetBytes(), coins)
	}
}

// Flush must leave the coins it just wrote in RAM. Wiping them made the next
// blocks re-read every input from the chainstate.
func TestFlushKeepsHotCoinsInRAM(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	txs := testChainTxs(t, 0, nil, 0, false)
	if err := disk.ApplyParsedTxs(txs, 0); err != nil {
		t.Fatal(err)
	}
	if err := disk.Flush(); err != nil {
		t.Fatal(err)
	}
	key := UtxoOutpointKey(txs[0].TxHash(), 0)
	disk.mu.RLock()
	c, ok := disk.coins[key]
	disk.mu.RUnlock()
	if !ok || c.dirty() || c.fresh() || c.spent() || c.value != txs[0].Vout[0].Value {
		t.Fatalf("hot coin ok=%v dirty=%v fresh=%v spent=%v value=%d", ok, c.dirty(), c.fresh(), c.spent(), c.value)
	}
	if disk.FlushedTipHeight() != 0 {
		t.Fatalf("flushed tip %d", disk.FlushedTipHeight())
	}
}

// Test-only fixture: a clean read-through must not force a flush that wipes outputs
// this catch-up just created. Those dirty coins are what the next blocks spend.
func TestMaybeFlushTrimsCleanReadThroughBeforeWipingDirty(t *testing.T) {
	root := t.TempDir()
	disk, _, err := OpenUtxoCache(root, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := disk.ApplyParsedTxs(testChainTxs(t, 0, nil, 0, false), 0); err != nil {
		t.Fatal(err)
	}
	if disk.FlushedTipHeight() >= 0 {
		t.Fatal("first block should stay dirty in RAM under a large budget")
	}
	disk.lock()
	base := disk.approxMemoryBytesLocked()
	var clean [36]byte
	clean[0] = 0xab
	disk.coins[clean] = utxoCoin{value: 1, height: 1, pkLen: 1, pk: [utxoInlineScript]byte{0x51}}
	mem := disk.approxMemoryBytesLocked()
	disk.budget = (base + mem) / 2
	if base >= disk.budget || mem < disk.budget {
		disk.unlock()
		t.Fatalf("budget math base=%d mem=%d budget=%d", base, mem, disk.budget)
	}
	if err := disk.maybeFlushLocked(); err != nil {
		disk.unlock()
		t.Fatal(err)
	}
	if _, ok := disk.coins[clean]; ok {
		disk.unlock()
		t.Fatal("clean read-through coin should be trimmed")
	}
	if len(disk.coins) == 0 {
		disk.unlock()
		t.Fatal("dirty block outputs must stay in RAM")
	}
	flushed := disk.db.tip
	disk.unlock()
	if flushed >= 0 {
		t.Fatal("trim should not flush the dirty set to disk")
	}
	if disk.TipHeight() != 0 {
		t.Fatalf("tip %d", disk.TipHeight())
	}
}

func TestFlushUndoRollbackRestoresSpentCoin(t *testing.T) {
	dir := t.TempDir()
	u, _, err := OpenUtxoCache(dir, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	txs0 := testChainTxs(t, 0, nil, 0, false)
	if err := u.ApplyParsedTxs(txs0, 0); err != nil {
		t.Fatal(err)
	}
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	cb := txs0[0]
	spend := []wire.TxIn{{PrevHash: cb.TxHash(), PrevIdx: 0, Script: []byte{0x51}}}
	txs1 := testChainTxs(t, 1, spend, 1, false)
	if err := u.ApplyParsedTxs(txs1, 1); err != nil {
		t.Fatal(err)
	}
	u.lock()
	if err := u.writeFlushUndoLocked(0, 1); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	k := outpointKey(cb.TxHash(), 0)
	if err := u.db.db.Delete(utxoCoinKey(k), pebble.Sync); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	pm, _ := json.Marshal(struct{ From, To int64 }{0, 1})
	if err := u.db.db.Set(utxoMetaPending, pm, pebble.Sync); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	u.db.pendingFrom, u.db.pendingTo = 0, 1
	u.coins = make(map[[36]byte]utxoCoin)
	u.unlock()

	if err := u.RollbackFlushUndo(); err != nil {
		t.Fatal(err)
	}
	if u.TipHeight() != 0 {
		t.Fatalf("tip %d want 0", u.TipHeight())
	}
	if _, ok := u.UnspentHeight(cb.TxHash(), 0); !ok {
		t.Fatal("spent coin not restored by undo")
	}
	if _, _, ok := u.PendingReplayRange(); ok {
		t.Fatal("pending marker survived rollback")
	}
	if u.HasFlushUndo() {
		t.Fatal("undo file survived rollback")
	}
}

// Test-only fixture: a disk coin spent while outside the working set keeps its
// full record in the tombstone; rollback must restore it byte for byte.
func TestFlushUndoRollbackUsesTombstoneDiskImage(t *testing.T) {
	dir := t.TempDir()
	u, _, err := OpenUtxoCache(dir, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	txs0 := testChainTxs(t, 0, nil, 0, false)
	if err := u.ApplyParsedTxs(txs0, 0); err != nil {
		t.Fatal(err)
	}
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	cb := txs0[0]
	k := outpointKey(cb.TxHash(), 0)
	u.lock()
	before, found, err := u.db.get(k)
	u.coins = make(map[[36]byte]utxoCoin)
	u.unlock()
	if err != nil || !found {
		t.Fatalf("flushed coin missing: %v", err)
	}
	spend := []wire.TxIn{{PrevHash: cb.TxHash(), PrevIdx: 0, Script: []byte{0x51}}}
	if err := u.ApplyParsedTxs(testChainTxs(t, 1, spend, 1, false), 1); err != nil {
		t.Fatal(err)
	}
	u.lock()
	if c := u.coins[k]; !c.spent() || c.flags&utxoCoinFlagDiskImage == 0 {
		u.unlock()
		t.Fatal("spend outside the working set should keep the disk image")
	}
	if err := u.writeFlushUndoLocked(0, 1); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	if err := u.db.db.Delete(utxoCoinKey(k), pebble.Sync); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	pm, _ := json.Marshal(struct{ From, To int64 }{0, 1})
	if err := u.db.db.Set(utxoMetaPending, pm, pebble.Sync); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	u.db.pendingFrom, u.db.pendingTo = 0, 1
	u.coins = make(map[[36]byte]utxoCoin)
	u.unlock()

	if err := u.RollbackFlushUndo(); err != nil {
		t.Fatal(err)
	}
	u.lock()
	after, found, err := u.db.get(k)
	u.unlock()
	if err != nil || !found {
		t.Fatal("spent coin not restored from tombstone image")
	}
	if after.Value != before.Value || after.Height != before.Height || after.Coinbase != before.Coinbase || !bytes.Equal(after.PkScript, before.PkScript) {
		t.Fatalf("restored %+v want %+v", after, before)
	}
}

// Test-only fixture: FRESH outputs skip the pre-image disk read; rollback must
// still delete them after a partial flush wrote them to Pebble.
func TestFlushUndoRollbackDropsFreshCoin(t *testing.T) {
	dir := t.TempDir()
	u, _, err := OpenUtxoCache(dir, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	txs0 := testChainTxs(t, 0, nil, 0, false)
	if err := u.ApplyParsedTxs(txs0, 0); err != nil {
		t.Fatal(err)
	}
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	txs1 := testChainTxs(t, 1, nil, 0, false)
	if err := u.ApplyParsedTxs(txs1, 1); err != nil {
		t.Fatal(err)
	}
	k := outpointKey(txs1[0].TxHash(), 0)
	u.lock()
	if c, ok := u.coins[k]; !ok || !c.fresh() {
		u.unlock()
		t.Fatal("height-1 coinbase output should be FRESH")
	}
	if err := u.writeFlushUndoLocked(0, 1); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	v := encodeUtxoCoinValue(nil, 1, 1, true, []byte{0x51})
	if err := u.db.db.Set(utxoCoinKey(k), v, pebble.Sync); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	pm, _ := json.Marshal(struct{ From, To int64 }{0, 1})
	if err := u.db.db.Set(utxoMetaPending, pm, pebble.Sync); err != nil {
		u.unlock()
		t.Fatal(err)
	}
	u.db.pendingFrom, u.db.pendingTo = 0, 1
	u.coins = make(map[[36]byte]utxoCoin)
	u.unlock()

	if err := u.RollbackFlushUndo(); err != nil {
		t.Fatal(err)
	}
	if _, ok := u.UnspentHeight(txs1[0].TxHash(), 0); ok {
		t.Fatal("fresh coin survived rollback")
	}
	if _, ok := u.UnspentHeight(txs0[0].TxHash(), 0); !ok {
		t.Fatal("flushed height-0 coin lost by rollback")
	}
}
