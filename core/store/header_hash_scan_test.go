// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"path/filepath"
	"testing"

	"dogego/pow"
)

func headerWithNonce(n byte) []byte {
	h := make([]byte, 80)
	h[76] = n
	return h
}

func TestHeightsForHashesMonolith(t *testing.T) {
	dir := t.TempDir()
	headers := make([][]byte, 5)
	for i := range headers {
		headers[i] = headerWithNonce(byte(i + 1))
	}
	j, err := OpenHeaderJournal(filepath.Join(dir, "headers.bin"), headers[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendHeaders(headers[1:]); err != nil {
		t.Fatal(err)
	}
	target := pow.BlockHashLE(headers[3])
	missing := pow.BlockHashLE(headerWithNonce(99))
	got, err := j.HeightsForHashes(map[[32]byte]struct{}{
		target:  {},
		missing: {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got[target] != 3 {
		t.Fatalf("height %d", got[target])
	}
	if _, ok := got[missing]; ok {
		t.Fatal("unknown hash should be omitted")
	}
}

func TestHeaderHeightIndexRejectsPrefixOnlyMatchAndTrims(t *testing.T) {
	dir := t.TempDir()
	headers := make([][]byte, 6)
	for i := range headers {
		headers[i] = headerWithNonce(byte(i + 10))
	}
	j, err := OpenHeaderChain(dir, headers[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendHeaders(headers[1:]); err != nil {
		t.Fatal(err)
	}
	real := pow.BlockHashLE(headers[2])
	h, ok, err := j.HeightForHash(real)
	if err != nil || !ok || h != 2 {
		t.Fatalf("real id h=%d ok=%v err=%v", h, ok, err)
	}
	crafted := real
	crafted[31] ^= 0xff
	if _, ok, _ := j.HeightForHash(crafted); ok {
		t.Fatal("id sharing only the prefix must not resolve")
	}
	if got, err := j.HeightByDisplayHash(pow.BlockHashHex(headers[4])); err != nil || got != 4 {
		t.Fatalf("display lookup got=%d err=%v", got, err)
	}
	if err := j.TruncateToHeight(3); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := j.HeightForHash(pow.BlockHashLE(headers[4])); ok {
		t.Fatal("truncated height must leave the index")
	}
	next := headerWithNonce(77)
	if err := j.AppendHeaders([][]byte{next}); err != nil {
		t.Fatal(err)
	}
	if h, ok, _ := j.HeightForHash(pow.BlockHashLE(next)); !ok || h != 4 {
		t.Fatalf("appended header h=%d ok=%v", h, ok)
	}
}

func TestHeaderHeightIndexTailMerge(t *testing.T) {
	var x headerHeightIndex
	x.reset(0)
	x.built = true
	for i := 0; i < headerHeightTailMerge; i++ {
		var id [32]byte
		id[0], id[1], id[2] = byte(i), byte(i>>8), byte(i>>16)
		x.addTail(id, int64(i))
	}
	x.maybeMergeTail()
	if len(x.tail) != 0 || len(x.keys) != headerHeightTailMerge {
		t.Fatalf("tail=%d keys=%d", len(x.tail), len(x.keys))
	}
	var id [32]byte
	id[0], id[1] = 0x34, 0x12
	c := x.prefixCandidates(id)
	if len(c) != 1 || c[0] != 0x1234 {
		t.Fatalf("candidates %v", c)
	}
}

func TestHeightsForHashesSegments(t *testing.T) {
	dir := t.TempDir()
	headers := make([][]byte, 4)
	for i := range headers {
		headers[i] = headerWithNonce(byte(i + 3))
	}
	j, err := OpenHeaderChain(dir, headers[0])
	if err != nil {
		t.Fatal(err)
	}
	if j.seg == nil {
		t.Fatal("expected segment layout")
	}
	if err := j.AppendHeaders(headers[1:]); err != nil {
		t.Fatal(err)
	}
	target := pow.BlockHashLE(headers[2])
	got, err := j.HeightsForHashes(map[[32]byte]struct{}{target: {}})
	if err != nil {
		t.Fatal(err)
	}
	if got[target] != 2 {
		t.Fatalf("height %d", got[target])
	}
}
