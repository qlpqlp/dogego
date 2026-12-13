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

func TestRewindTipAndReplayRestoresWindow(t *testing.T) {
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

	disk, _, err := OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := disk.CatchUpFromChain(j, raw, chainLen-1); err != nil {
		t.Fatal(err)
	}
	if err := disk.Flush(); err != nil {
		t.Fatal(err)
	}
	tipBefore := disk.TipHeight()
	if tipBefore != chainLen-1 {
		t.Fatalf("tip %d want %d", tipBefore, chainLen-1)
	}
	refHash := disk.SerializedHashAtTip(j)

	if err := disk.RewindTipAndReplay(j, raw, 2); err != nil {
		t.Fatal(err)
	}
	if disk.TipHeight() != tipBefore {
		t.Fatalf("tip after rewind/replay %d want %d", disk.TipHeight(), tipBefore)
	}
	if got := disk.SerializedHashAtTip(j); got != refHash {
		t.Fatalf("hash after rewind/replay %s want %s", got, refHash)
	}
}
