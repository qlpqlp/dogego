// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"bytes"
	"crypto/sha256"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dogego/secp256k1"
	"dogego/secp256k1/ecdsa"
	"golang.org/x/crypto/ripemd160"

	"dogego/chain"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

func TestMempoolReorgCollectDisconnectedTxRawsSkipsCoinbase(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	genID := pow.BlockHashLE(genesisRaw[:80])
	if err := rs.Put(genID, genesisRaw); err != nil {
		t.Fatal(err)
	}

	spendA := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{0xa1}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1_000_000, PkScript: []byte{0x76, 0xa9, 0x14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 0x88, 0xac}}},
	}
	spendB := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{0xb2}, PrevIdx: 1, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 2_000_000, PkScript: []byte{0x76, 0xa9, 0x14, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 0x88, 0xac}}},
	}
	spendC := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{0xc3}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 3_000_000, PkScript: []byte{0x76, 0xa9, 0x14, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60, 0x88, 0xac}}},
	}
	rawA, err := spendA.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := spendB.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	rawC, err := spendC.Serialize()
	if err != nil {
		t.Fatal(err)
	}

	prevID := genID
	// Height 1: coinbase + A + B; height 2: coinbase + C.
	for h, extra := range [][]*wire.Tx{{spendA, spendB}, {spendC}} {
		height := int64(h + 1)
		prev, _ := j.ReadHeaderAt(height - 1)
		hdr := append([]byte(nil), prev...)
		copy(hdr[4:36], prevID[:])
		hdr[76] ^= byte(height)
		body := makeTestBlockWithTxs(t, hdr, append([]*wire.Tx{testCoinbaseTx(t)}, extra...))
		stored := append([]byte(nil), body[:80]...)
		id := pow.BlockHashLE(stored)
		if err := j.AppendHeaders([][]byte{stored}); err != nil {
			t.Fatal(err)
		}
		if err := rs.Put(id, body); err != nil {
			t.Fatal(err)
		}
		prevID = id
	}

	got := CollectDisconnectedTxRaws(j, rs, 0, 2)
	// Tip-down: height 2 (C) then height 1 reverse non-cb (B, A).
	if len(got) != 3 {
		t.Fatalf("collected %d txs want 3", len(got))
	}
	if !bytes.Equal(got[0], rawC) || !bytes.Equal(got[1], rawB) || !bytes.Equal(got[2], rawA) {
		t.Fatal("collected tx raws mismatch (tip-down / reverse within-block order)")
	}
	if onlyTip := CollectDisconnectedTxRaws(j, rs, 1, 2); len(onlyTip) != 1 || !bytes.Equal(onlyTip[0], rawC) {
		t.Fatalf("keepThrough=1: got %d want spendC only", len(onlyTip))
	}
}

func TestMempoolReorgTruncateCollectsThenResurrects(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenTxIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs.EnableTxIndexing(ix, true)
	genID := pow.BlockHashLE(genesisRaw[:80])
	if err := rs.Put(genID, genesisRaw); err != nil {
		t.Fatal(err)
	}

	spend := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{0xcc}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 3_000_000, PkScript: []byte{0x76, 0xa9, 0x14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 0x88, 0xac}}},
	}
	spendRaw, err := spend.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	spendID := mempool.TxIDDisplayHex(spend.TxHash())

	prev, _ := j.ReadHeaderAt(0)
	hdr := append([]byte(nil), prev...)
	copy(hdr[4:36], genID[:])
	hdr[76] ^= 1
	body := makeTestBlockWithTxs(t, hdr, []*wire.Tx{testCoinbaseTx(t), spend})
	stored := append([]byte(nil), body[:80]...)
	id := pow.BlockHashLE(stored)
	if err := j.AppendHeaders([][]byte{stored}); err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(id, body); err != nil {
		t.Fatal(err)
	}

	// UTXO tip stays at genesis: spend uses a synthetic prevout (collect/resurrect only).
	utxo := store.NewUtxoCache()
	bs := NewBlockStoreCtx(j, nil, p, rs, ix, utxo)
	if err := bs.RebuildUtxoThrough(0); err != nil {
		t.Fatal(err)
	}

	pool := mempool.New(10)
	if err := pool.Add(spendRaw); err != nil {
		t.Fatal(err)
	}
	_ = pool.RemoveForBlockRaw(body)
	if pool.ContainsTxID(spendID) {
		t.Fatal("spend should leave pool after RemoveForBlockRaw")
	}

	var (
		pendingMu sync.Mutex
		pending   [][]byte
		doneOnce  sync.Once
		done      = make(chan struct{})
	)
	bs.SetOnChainTruncating(func(keepThrough int64) {
		tipH, err := j.TipHeight()
		if err != nil || tipH <= keepThrough {
			return
		}
		raws := CollectDisconnectedTxRaws(j, rs, keepThrough, tipH)
		pendingMu.Lock()
		pending = raws
		pendingMu.Unlock()
	})
	bs.SetOnChainTruncated(func(keepThrough int64) {
		_ = keepThrough
		pendingMu.Lock()
		raws := pending
		pending = nil
		pendingMu.Unlock()
		admit := func(raw []byte) error {
			return pool.Add(raw)
		}
		ResurrectDisconnectedMempoolTxs(pool, nil, raws, admit)
		doneOnce.Do(func() { close(done) })
	})

	if err := TruncateChainToHeight(j, nil, bs, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnChainTruncated resurrect")
	}
	if !pool.ContainsTxID(spendID) {
		t.Fatal("spend should return to pool after truncate resurrect")
	}
	tip, err := j.TipHeight()
	if err != nil || tip != 0 {
		t.Fatalf("tip after truncate: %d err=%v", tip, err)
	}
}

func TestMempoolReorgResurrectAfterRemoveForBlock(t *testing.T) {
	sec := make([]byte, 32)
	sec[0] = 0x42
	priv, pub := secp256k1.PrivKeyFromBytes(sec)
	pubC := pub.SerializeCompressed()
	h160 := testHash160(pubC)
	pkScript := append([]byte{0x76, 0xa9, 0x14}, h160[:]...)
	pkScript = append(pkScript, 0x88, 0xac)

	funding := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{0x11}, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 2_000_000_000, PkScript: pkScript}},
	}
	fundRaw, err := funding.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	spend := signedP2PKHSpendTest(t, funding, pkScript, priv, pubC, 1_900_000_000)
	spendRaw, err := spend.Serialize()
	if err != nil {
		t.Fatal(err)
	}

	pool := mempool.New(10)
	if err := pool.Add(fundRaw); err != nil {
		t.Fatal(err)
	}
	adm := consensus.MempoolAdmission{
		View: consensus.AdmissionPrevOutView(pool, nil, nil),
		Pool: pool,
		Net:  chain.RebootTestnet,
	}
	if err := consensus.AcceptMempoolTxWithOrphans(spendRaw, spend, pool, nil, adm, "test"); err != nil {
		t.Fatal(err)
	}
	spendID := mempool.TxIDDisplayHex(spend.TxHash())
	if !pool.ContainsTxID(spendID) {
		t.Fatal("spend should be in pool before block")
	}

	pb := &wire.ParsedBlock{Txs: []*wire.Tx{testCoinbaseTx(t), spend}}
	_ = pool.RemoveForBlock(pb)
	if pool.ContainsTxID(spendID) {
		t.Fatal("spend should leave pool after RemoveForBlock")
	}

	admit := func(raw []byte) error {
		tx, err := wire.DeserializeTx(raw)
		if err != nil {
			return err
		}
		return consensus.AcceptMempoolTxWithOrphans(raw, tx, pool, nil, adm, "reorg")
	}
	nOk, nSkip := ResurrectDisconnectedMempoolTxs(pool, nil, [][]byte{spendRaw}, admit)
	if nOk != 1 || nSkip != 0 {
		t.Fatalf("resurrect accepted=%d skipped=%d", nOk, nSkip)
	}
	if !pool.ContainsTxID(spendID) {
		t.Fatal("spend should return to pool after resurrect")
	}
}

func makeTestBlockWithTxs(t *testing.T, h80 []byte, txs []*wire.Tx) []byte {
	t.Helper()
	if len(txs) == 0 {
		t.Fatal("need at least one tx")
	}
	hdr := append([]byte(nil), h80...)
	if len(hdr) < 80 {
		t.Fatalf("header len %d", len(hdr))
	}
	root := wire.BlockMerkleRoot(txs)
	copy(hdr[36:68], root[:])
	var hdr80 [80]byte
	copy(hdr80[:], hdr[:80])
	raws := make([][]byte, len(txs))
	for i, tx := range txs {
		ser, err := tx.Serialize()
		if err != nil {
			t.Fatal(err)
		}
		raws[i] = ser
	}
	body, err := wire.SerializeBlockFromTxRaws(hdr80, nil, raws)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func testCoinbaseTx(t *testing.T) *wire.Tx {
	t.Helper()
	return &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: [32]byte{}, PrevIdx: 0xffffffff, Script: []byte{2, 0}, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 50e8, PkScript: []byte{0x51}}},
	}
}

func signedP2PKHSpendTest(t *testing.T, funding *wire.Tx, pkScript []byte, priv *secp256k1.PrivateKey, pubC []byte, outVal int64) *wire.Tx {
	t.Helper()
	spend := &wire.Tx{
		Version: 1,
		Vin: []wire.TxIn{{
			PrevHash: funding.TxHash(),
			PrevIdx:  0,
			Sequence: 0xffffffff,
		}},
		Vout: []wire.TxOut{{Value: outVal, PkScript: append([]byte(nil), pkScript...)}},
	}
	digest, err := wire.CalcSignatureHashLegacy(pkScript, wire.SigHashAll, spend, 0)
	if err != nil {
		t.Fatal(err)
	}
	sig := ecdsa.Sign(priv, digest[:])
	sigBytes := append(sig.Serialize(), byte(wire.SigHashAll))
	var scriptSig []byte
	scriptSig = append(scriptSig, byte(len(sigBytes)))
	scriptSig = append(scriptSig, sigBytes...)
	scriptSig = append(scriptSig, byte(len(pubC)))
	scriptSig = append(scriptSig, pubC...)
	spend.Vin[0].Script = scriptSig
	return spend
}

func testHash160(b []byte) [20]byte {
	sh := sha256.Sum256(b)
	r := ripemd160.New()
	_, _ = r.Write(sh[:])
	var out [20]byte
	copy(out[:], r.Sum(nil))
	return out
}
