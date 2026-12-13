// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"dogego/secp256k1"
	"dogego/secp256k1/ecdsa"
	"dogego/wire"
)

type slicePrevOutView struct {
	pk []byte
}

func (v slicePrevOutView) Lookup([32]byte, uint32) (PrevOut, bool) {
	return PrevOut{Value: 1_000_000, PkScript: v.pk}, true
}

func queueSignedP2PKH(t *testing.T, prev [32]byte) (*wire.Tx, []byte) {
	t.Helper()
	sec := make([]byte, 32)
	sec[0] = 0x42
	priv, pub := secp256k1.PrivKeyFromBytes(sec)
	pubC := pub.SerializeCompressed()
	h160 := hash160(pubC)
	redeem := append([]byte{0x76, 0xa9, 0x14}, h160[:]...)
	redeem = append(redeem, 0x88, 0xac)
	tx := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevHash: prev, PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: []byte{0x51}}},
	}
	digest, err := wire.CalcSignatureHashLegacy(redeem, wire.SigHashAll, tx, 0)
	if err != nil {
		t.Fatal(err)
	}
	sig := ecdsa.Sign(priv, digest[:])
	tx.Vin[0].Script = buildP2PKHScriptSig(append(sig.Serialize(), byte(wire.SigHashAll)), pubC)
	return tx, append([]byte(nil), redeem...)
}

func TestScriptCheckQueueSnapshotsPrevoutScript(t *testing.T) {
	tx, pk := queueSignedP2PKH(t, [32]byte{1})
	view := slicePrevOutView{pk: pk}
	batch := newScriptCheckQueue(2).begin()
	if err := batch.enqueueTx(4, tx, view, 0); err != nil {
		t.Fatal(err)
	}
	// The connect thread may reuse or drop this buffer after the snapshot.
	pk[0] = 0
	if err := batch.wait(); err != nil {
		t.Fatal(err)
	}
}

func TestScriptCheckQueueKeepsEarliestInput(t *testing.T) {
	txHi, pk := queueSignedP2PKH(t, [32]byte{9})
	txLo, _ := queueSignedP2PKH(t, [32]byte{3})
	txHi.Vin[0].Script[1] ^= 0xff
	txLo.Vin[0].Script[1] ^= 0xff
	view := slicePrevOutView{pk: pk}
	batch := newScriptCheckQueue(2).begin()
	if err := batch.enqueueTx(5, txHi, view, 0); err != nil {
		t.Fatal(err)
	}
	if err := batch.enqueueTx(2, txLo, view, 0); err != nil {
		t.Fatal(err)
	}
	err := batch.wait()
	if err == nil || !strings.Contains(err.Error(), "tx 2: input 0:") {
		t.Fatal(err)
	}
}

func TestScriptCheckQueueAllowsGapBetweenInputs(t *testing.T) {
	tx1, pk := queueSignedP2PKH(t, [32]byte{1})
	tx2, _ := queueSignedP2PKH(t, [32]byte{2})
	view := slicePrevOutView{pk: pk}
	batch := newScriptCheckQueue(2).begin()
	if err := batch.enqueueTx(1, tx1, view, 0); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for batch.left.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("first input did not finish")
		}
		runtime.Gosched()
	}
	if err := batch.enqueueTx(2, tx2, view, 0); err != nil {
		t.Fatal(err)
	}
	if err := batch.wait(); err != nil {
		t.Fatal(err)
	}
}
