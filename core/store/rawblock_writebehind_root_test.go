// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"errors"
	"testing"

	"dogego/pow"
)

func TestWriteBehindStageReturnsFullWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	rs, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs.EnableWriteBehind()
	t.Cleanup(func() { _ = rs.Flush() })
	if rs.writeBehind == nil {
		t.Fatal("expected write-behind")
	}
	rs.writeBehind.setMaxBytes(64)
	raw := make([]byte, 128)
	var hash [32]byte
	hash[0] = 1
	err = rs.writeBehind.stage(hash, raw)
	if !errors.Is(err, ErrWriteBehindFull) {
		t.Fatalf("err=%v want ErrWriteBehindFull", err)
	}
}

func TestWriteBehindLowerCapKeepsStagedBodies(t *testing.T) {
	dir := t.TempDir()
	rs, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs.EnableWriteBehind()
	t.Cleanup(func() { _ = rs.Flush() })
	rs.writeBehind.setMaxBytes(1000)
	raw := make([]byte, 400)
	var hash [32]byte
	hash[0] = 7
	if err := rs.writeBehind.stage(hash, raw); err != nil {
		t.Fatal(err)
	}
	rs.writeBehind.setMaxBytes(200)
	var hash2 [32]byte
	hash2[0] = 8
	err = rs.writeBehind.stage(hash2, raw)
	if !errors.Is(err, ErrWriteBehindFull) {
		t.Fatalf("err=%v want full after the cap drop", err)
	}
	if got := rs.WriteBehindQueuedBytes(); got > 400 {
		t.Fatalf("queued=%d grew past the body already accepted", got)
	}
	if !rs.writeBehind.has(hash) && rs.WriteBehindQueuedBytes() != 0 {
		t.Fatal("lowering the cap must not drop a staged body")
	}
}

func TestWriteBehindFlushDoesNotCloseHandles(t *testing.T) {
	dir := t.TempDir()
	g80 := make([]byte, 80)
	rs, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs.EnableWriteBehind()
	t.Cleanup(func() { _ = rs.Flush() })
	rs.Flush() // mid-run flush must not panic / close
	raw := MakeTestBlockRaw(t, g80)
	hash := pow.BlockHashLE(raw[:80])
	if err := rs.Put(hash, raw); err != nil {
		t.Fatalf("Put after Flush: %v", err)
	}
}

func TestRawBlockStoreCloseStopsWriteBehind(t *testing.T) {
	dir := t.TempDir()
	rs, err := OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs.EnableWriteBehind()
	if rs.writeBehind == nil {
		t.Fatal("expected write-behind")
	}
	raw, hash := TestMinimalBlock()
	if err := rs.Put(hash, raw); err != nil {
		t.Fatal(err)
	}
	if err := rs.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}
	if !rs.closed.Load() {
		t.Fatal("expected closed to be true")
	}
	select {
	case <-rs.writeBehind.stop:
		// OK - stop channel is closed
	default:
		t.Fatal("expected writeBehind.stop channel to be closed")
	}
}
