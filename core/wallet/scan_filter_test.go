// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"testing"

	"dogego/consensus"
	"dogego/store"
)

func TestFilterSkipStoredBody(t *testing.T) {
	fx, err := store.OpenBlockFilterIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hash := [32]byte{1, 2, 3, 4, 5, 6, 7, 8, 9}
	watched := []byte{0x76, 0xa9, 0x14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 0x88, 0xac}
	other := []byte{0x76, 0xa9, 0x14, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0x88, 0xac}
	enc := consensus.BuildBasicGCSFilter(hash, [][]byte{other}, nil)
	if err := fx.Put(hash, enc, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if !filterSkipStoredBody(fx, hash, [][]byte{watched}) {
		t.Fatal("filter miss must skip the raw body")
	}
	if filterSkipStoredBody(fx, hash, [][]byte{other}) {
		t.Fatal("filter hit must read the raw body")
	}
	if filterSkipStoredBody(fx, hash, [][]byte{watched, other}) {
		t.Fatal("a later script hit must read the raw body")
	}
	if filterSkipStoredBody(nil, hash, [][]byte{watched}) {
		t.Fatal("no filter index must full-scan")
	}
	missing := [32]byte{9, 8, 7}
	if filterSkipStoredBody(fx, missing, [][]byte{watched}) {
		t.Fatal("missing filter file must full-scan")
	}
}

func TestFilterCoversScanHeight(t *testing.T) {
	if filterCoversScanHeight(-1, 100) {
		t.Fatal("unknown watermark must not consult filters")
	}
	if filterCoversScanHeight(50, 51) {
		t.Fatal("height above the watermark must not consult filters")
	}
	if !filterCoversScanHeight(50, 50) {
		t.Fatal("watermark height is covered")
	}
	if !filterCoversScanHeight(50, 0) {
		t.Fatal("genesis under the watermark is covered")
	}
}
