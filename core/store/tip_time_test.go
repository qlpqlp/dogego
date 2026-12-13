// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestDashboardTipAndTipTimeNoWait(t *testing.T) {
	dir := t.TempDir()
	gen := make([]byte, 80)
	nTime := uint32(time.Now().Unix() - 30)
	binary.LittleEndian.PutUint32(gen[68:72], nTime)
	j, err := OpenHeaderChain(dir, gen)
	if err != nil {
		t.Fatal(err)
	}
	tip, _, ok := j.DashboardTip()
	if !ok || tip != 0 {
		t.Fatalf("genesis tip=%d ok=%v", tip, ok)
	}
	if got := j.TipTimeUnix(); got != int64(nTime) {
		t.Fatalf("genesis nTime=%d want %d", got, nTime)
	}
	next := make([]byte, 80)
	copy(next, gen)
	nextTime := nTime + 60
	binary.LittleEndian.PutUint32(next[68:72], nextTime)
	next[0] = 1
	if err := j.AppendWireHeaderBatch(next); err != nil {
		t.Fatal(err)
	}
	tip, _, ok = j.DashboardTip()
	if !ok || tip != 1 {
		t.Fatalf("appended tip=%d ok=%v", tip, ok)
	}
	if got := j.TipTimeUnix(); got != int64(nextTime) {
		t.Fatalf("appended nTime=%d want %d", got, nextTime)
	}
}
