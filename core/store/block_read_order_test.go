// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"testing"

	"dogego/pow"
)

func TestGetInFileOrderPreservesRequestOrder(t *testing.T) {
	dir := t.TempDir()
	rs, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	var hashes [][32]byte
	var bodies [][]byte
	for i := 0; i < 3; i++ {
		h := append([]byte(nil), g80[:]...)
		h[76] = byte(i + 1)
		raw := MakeTestBlockRaw(t, h)
		id := pow.BlockHashLE(raw[:80])
		if err := rs.Put(id, raw); err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, id)
		bodies = append(bodies, append([]byte(nil), raw...))
	}
	want := [][32]byte{hashes[2], hashes[0], hashes[1]}
	got, err := rs.GetInFileOrder(want)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !bytes.Equal(got[0], bodies[2]) || !bytes.Equal(got[1], bodies[0]) || !bytes.Equal(got[2], bodies[1]) {
		t.Fatal("file-order read did not come back in request order")
	}
	var missing [32]byte
	missing[0] = 0x9
	got, err = rs.GetInFileOrder([][32]byte{hashes[0], missing, hashes[2]})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !bytes.Equal(got[0], bodies[0]) || got[1] != nil || !bytes.Equal(got[2], bodies[2]) {
		t.Fatal("missing hash in the window should be a hole, not a failed batch")
	}
}
