// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"errors"
	"testing"

	"dogego/wire"
)

type alreadyBlockIndex struct{}

func (alreadyBlockIndex) Lookup(string) ([32]byte, uint32, error) {
	return [32]byte{}, 0, nil
}

func TestAcceptRejectsTxAlreadyInBlock(t *testing.T) {
	tx := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{PrevIdx: 1, Script: []byte{0x51}}},
		Vout:    []wire.TxOut{{Value: 1, PkScript: []byte{0x51}}},
	}
	err := AcceptMempoolTxAdmission(tx, MempoolAdmission{Index: alreadyBlockIndex{}})
	if !errors.Is(err, ErrTxAlreadyInBlock) {
		t.Fatalf("got %v", err)
	}
}
