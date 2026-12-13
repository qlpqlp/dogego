/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
package rpc

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	"dogego/chain"
	"dogego/consensus"
	"dogego/pqcrypto"
	"dogego/primitives"
	"dogego/store"
	"dogego/wire"
)

// Primary wallet script must not be used when vin[0] spends a different prevout.
func TestPQCarrierSighashUsesAuthorizedPrevout(t *testing.T) {
	primary := []byte{
		0x76, 0xa9, 0x14,
		0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa,
		0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa,
		0x88, 0xac,
	}
	authorized := []byte{
		0x76, 0xa9, 0x14,
		0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb,
		0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb,
		0x88, 0xac,
	}
	coin := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevIdx: 0xffffffff, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 50e8, PkScript: authorized}},
	}
	utxo := store.NewUtxoCache()
	pb := &wire.ParsedBlock{Header: primitives.BlockHeader{Version: 1, Timestamp: 1}, Txs: []*wire.Tx{coin}}
	if err := utxo.ApplyBlock(pb, 0); err != nil {
		t.Fatal(err)
	}
	paths := &DataPaths{Utxo: utxo}
	txBase := &wire.Tx{
		Version: 2,
		Vin: []wire.TxIn{{
			PrevHash: coin.TxHash(),
			PrevIdx:  0,
			Sequence: 0xffffffff,
		}},
		Vout: []wire.TxOut{
			{Value: 20e8, PkScript: primary},
			{Value: 29e8, PkScript: authorized},
		},
	}
	got, err := rpcResolvePQAuthorizedScript(paths, nil, nil, txBase, 0)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(got) != hex.EncodeToString(authorized) {
		t.Fatalf("got %x want authorized prevout", got)
	}
	if hex.EncodeToString(got) == hex.EncodeToString(primary) {
		t.Fatal("must not use primary wallet script when prevout differs")
	}

	scheme := pqcrypto.Falcon512{}
	seed := pqcrypto.DeriveSeed([]byte("prevout-bind"), "falcon")
	pk, sk, err := scheme.GenerateKey(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	planWrong, err := consensus.BuildPQCarrierTransactions(txBase, scheme, pk, sk, 0, primary, wire.SigHashAll, consensus.PQCarrierMinOutputKoinu())
	if err != nil {
		t.Fatal(err)
	}
	planRight, err := consensus.BuildPQCarrierTransactions(txBase, scheme, pk, sk, 0, authorized, wire.SigHashAll, consensus.PQCarrierMinOutputKoinu())
	if err != nil {
		t.Fatal(err)
	}
	if planWrong.Sighash32 == planRight.Sighash32 {
		t.Fatal("sighash must change when scriptCode changes")
	}
	outWrong, err := consensus.VerifyPQCarrierPair(planWrong.TXC, planWrong.TXR, 0, authorized, wire.SigHashAll, scheme)
	if err != nil {
		t.Fatal(err)
	}
	if outWrong["pq_verify"] == "passed" {
		t.Fatal("verify with correct prevout must fail when signed with wrong scriptCode")
	}
	outRight, err := consensus.VerifyPQCarrierPair(planRight.TXC, planRight.TXR, 0, authorized, wire.SigHashAll, scheme)
	if err != nil {
		t.Fatal(err)
	}
	if outRight["pq_verify"] != "passed" || outRight["valid"] != true {
		t.Fatalf("expected pass with authorized prevout: %v", outRight)
	}
	if planRight.PartTotal != 1 && planRight.PartTotal != 2 {
		t.Fatalf("falcon part_total=%d want 1 or 2 (classic compressed)", planRight.PartTotal)
	}
	if len(planRight.Sig) < 42 || planRight.Sig[0] != 0x39 || len(planRight.PK) != 897 {
		t.Fatalf("classic falcon pk=%d sig=%d header=%#x", len(planRight.PK), len(planRight.Sig), planRight.Sig[0])
	}
	_ = chain.MainnetDogecoin
}

func TestExecDogegoVerifyPQCarrierAutoPrevout(t *testing.T) {
	authorized := []byte{
		0x76, 0xa9, 0x14,
		0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa,
		0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00, 0x11, 0x22, 0x33, 0x44,
		0x88, 0xac,
	}
	coin := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevIdx: 0xffffffff, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 50e8, PkScript: authorized}},
	}
	utxo := store.NewUtxoCache()
	pb := &wire.ParsedBlock{Header: primitives.BlockHeader{Version: 1, Timestamp: 1}, Txs: []*wire.Tx{coin}}
	_ = utxo.ApplyBlock(pb, 0)
	paths := &DataPaths{Utxo: utxo}

	scheme := pqcrypto.Falcon512{}
	seed := pqcrypto.DeriveSeed([]byte("auto-prevout"), "falcon")
	pk, sk, err := scheme.GenerateKey(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	txBase := &wire.Tx{
		Version: 2,
		Vin:     []wire.TxIn{{PrevHash: coin.TxHash(), PrevIdx: 0, Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 40e8, PkScript: authorized}},
	}
	plan, err := consensus.BuildPQCarrierTransactions(txBase, scheme, pk, sk, 0, authorized, wire.SigHashAll, consensus.PQCarrierMinOutputKoinu())
	if err != nil {
		t.Fatal(err)
	}
	txcHex, _ := serializeTxHex(plan.TXC)
	txrHex, _ := serializeTxHex(plan.TXR)
	req, _ := json.Marshal(map[string]string{
		"txc_hex": txcHex,
		"txr_hex": txrHex,
	})
	res, code, msg := execDogegoVerifyPQCarrier(paths, nil, nil, []json.RawMessage{req})
	if code != 0 {
		t.Fatalf("code=%d msg=%q", code, msg)
	}
	m := res.(map[string]interface{})
	if m["valid"] != true || m["pq_verify"] != "passed" {
		t.Fatalf("%v", m)
	}
}
