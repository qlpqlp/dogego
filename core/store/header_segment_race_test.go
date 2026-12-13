// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dogego/pow"
)

func TestHeaderSegmentPhantomTipClampsOnRead(t *testing.T) {
	dir := t.TempDir()
	gen := make([]byte, 80)
	j, err := OpenHeaderChain(dir, gen)
	if err != nil {
		t.Fatal(err)
	}
	batch := make([]byte, 80*2)
	for i := 0; i < 2; i++ {
		copy(batch[i*80:(i+1)*80], gen)
		binaryPutNonce(batch[i*80:], uint32(i+1))
	}
	if err := j.AppendWireHeaderBatch(batch); err != nil {
		t.Fatal(err)
	}
	j.seg.mu.Lock()
	j.seg.manifest.TipHeight = 3 // one past the last stored header (height 2)
	j.seg.mu.Unlock()

	if _, err := j.ReadHeaderAt(3); err == nil {
		t.Fatal("phantom height 3 must not read as a stored header")
	}
	j.seg.mu.RLock()
	tip := j.seg.manifest.TipHeight
	j.seg.mu.RUnlock()
	if tip != 2 {
		t.Fatalf("tip after clamp=%d want 2", tip)
	}
	h, err := j.ReadHeaderAt(2)
	if err != nil {
		t.Fatal(err)
	}
	if h[76] != 2 {
		t.Fatalf("height 2 nonce=%d", h[76])
	}
	hash, err := j.LastTipHash()
	if err != nil {
		t.Fatal(err)
	}
	if hash != pow.BlockHashLE(h) {
		t.Fatal("tip hash does not match the last readable header")
	}
}

func TestHeaderSegmentStaleAppendDoesNotPublishOverNewTip(t *testing.T) {
	dir := t.TempDir()
	gen := make([]byte, 80)
	j, err := OpenHeaderChain(dir, gen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testBeforeSegmentRelock = nil })
	testBeforeSegmentRelock = func() {
		testBeforeSegmentRelock = nil
		h := append([]byte(nil), gen...)
		binaryPutNonce(h, 2)
		if err := j.AppendWireHeaderBatch(h); err != nil {
			t.Errorf("winner append: %v", err)
		}
	}
	stale := append([]byte(nil), gen...)
	binaryPutNonce(stale, 1)
	err = j.AppendWireHeaderBatch(stale)
	if err == nil || !strings.Contains(err.Error(), "retry getheaders") {
		t.Fatalf("stale append err=%v", err)
	}
	h, err := j.ReadHeaderAt(1)
	if err != nil {
		t.Fatal(err)
	}
	if h[76] != 2 {
		t.Fatalf("height 1 nonce=%d want winner header 2", h[76])
	}
	tip, err := j.TipHeight()
	if err != nil || tip != 1 {
		t.Fatalf("tip=%d err=%v want 1", tip, err)
	}
	seg := filepath.Join(dir, "headers", "seg", "0000000000.bin")
	st, err := os.Stat(seg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 160 {
		t.Fatalf("segment size %d want 160 (genesis + one header)", st.Size())
	}
	// The rejected header can still extend the chain on retry.
	if err := j.AppendWireHeaderBatch(stale); err != nil {
		t.Fatal(err)
	}
	tip, _ = j.TipHeight()
	if tip != 2 {
		t.Fatalf("tip after retry=%d want 2", tip)
	}
	if _, err := j.ReadHeaderAt(tip); err != nil {
		t.Fatal(err)
	}
	st, err = os.Stat(seg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != int64(tip+1)*80 {
		t.Fatalf("segment size %d want %d", st.Size(), int64(tip+1)*80)
	}
}
