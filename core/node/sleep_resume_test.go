// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"

	"dogego/pow"
	"dogego/store"
)

func TestDetectSleepResume(t *testing.T) {
	now := time.Now()
	if _, ok := DetectSleepResume(time.Time{}, now); ok {
		t.Fatal("zero last must not look like resume")
	}
	if _, ok := DetectSleepResume(now.Add(-3*time.Second), now); ok {
		t.Fatal("3s live-loop tick must not look like resume")
	}
	if _, ok := DetectSleepResume(now.Add(-21*time.Second), now); ok {
		t.Fatal("21s locator/disk hitch must not look like sleep/hibernate")
	}
	if _, ok := DetectSleepResume(now.Add(-2*time.Minute), now); !ok {
		t.Fatal("2m gap looks like resume; run.go must reset lastLiveLoopAt after startup probe")
	}
	slept, ok := DetectSleepResume(now.Add(-8*time.Hour), now)
	if !ok {
		t.Fatal("8h jump must look like sleep/hibernate resume")
	}
	if slept < 7*time.Hour {
		t.Fatalf("slept=%s", slept)
	}
}

func TestHeaderTipStaleAndChase(t *testing.T) {
	dir := t.TempDir()
	h80 := make([]byte, 80)
	binary.LittleEndian.PutUint32(h80[68:72], uint32(1_700_000_000))
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), h80)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1_700_000_000 + 30)
	if HeaderTipStale(j, now) {
		t.Fatal("30s old header must not be stale")
	}
	if ShouldChaseNetworkHeaderTip(j, 0, now) {
		t.Fatal("fresh tip with no peer lead must not chase")
	}
	// A 3-minute gap is a normal Dogecoin block interval (~5% of blocks); it
	// must not trigger recovery/redials when no peer claims to be ahead.
	now = int64(1_700_000_000 + 3*60)
	if HeaderTipStale(j, now) {
		t.Fatal("3min old header is a normal block gap, must not be stale")
	}
	if ShouldChaseNetworkHeaderTip(j, 0, now) {
		t.Fatal("normal block gap with no peer lead must not chase")
	}
	now = int64(1_700_000_000) + int64(headerTipStaleFloor.Seconds()) + 60
	if !HeaderTipStale(j, now) {
		t.Fatal("tip older than the stale floor must be stale (sleep or dead mesh)")
	}
	if !ShouldChaseNetworkHeaderTip(j, 0, now) {
		t.Fatal("stale header tip must chase even when handshake height matches")
	}
	if !ShouldChaseNetworkHeaderTip(j, 1, int64(1_700_000_000+30)) {
		t.Fatal("peer start height ahead of genesis must chase")
	}
}

// The stale window follows observed block spacing: slow stretches (difficulty
// still adjusting) widen it, bounded by the floor and ceiling.
func TestHeaderTipStaleWindowAdaptsToSpacing(t *testing.T) {
	dir := t.TempDir()
	g := make([]byte, 80)
	binary.LittleEndian.PutUint32(g[68:72], uint32(1_700_000_000))
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g)
	if err != nil {
		t.Fatal(err)
	}
	// Single header: spacing unknown → floor.
	if got := headerTipStaleAfterFor(j, 0); got != headerTipStaleFloor {
		t.Fatalf("unknown spacing window=%s want floor %s", got, headerTipStaleFloor)
	}
	// Test-only fixture: 30 headers 60 s apart (no PoW; only nTime matters here).
	prev := g
	tm := uint32(1_700_000_000)
	var batch [][]byte
	for i := 0; i < 30; i++ {
		tm += 60
		h := make([]byte, 80)
		ph := pow.BlockHashLE(prev[:])
		copy(h[4:36], ph[:])
		binary.LittleEndian.PutUint32(h[68:72], tm)
		batch = append(batch, h)
		prev = h
	}
	if err := j.AppendHeaders(batch); err != nil {
		t.Fatal(err)
	}
	tip, _ := j.TipHeight()
	if got := headerTipStaleAfterFor(j, tip); got != headerTipStaleFloor {
		t.Fatalf("60s spacing → 10×60s = floor; got %s", got)
	}
	// Slow stretch: 150 s per block → 25 min window (within the ceiling).
	batch = batch[:0]
	for i := 0; i < 30; i++ {
		tm += 150
		h := make([]byte, 80)
		ph := pow.BlockHashLE(prev[:])
		copy(h[4:36], ph[:])
		binary.LittleEndian.PutUint32(h[68:72], tm)
		batch = append(batch, h)
		prev = h
	}
	if err := j.AppendHeaders(batch); err != nil {
		t.Fatal(err)
	}
	tip, _ = j.TipHeight()
	if got := headerTipStaleAfterFor(j, tip); got != 25*time.Minute {
		t.Fatalf("150s spacing window=%s want 25m", got)
	}
	// Very slow stretch is capped at the ceiling.
	batch = batch[:0]
	for i := 0; i < 30; i++ {
		tm += 600
		h := make([]byte, 80)
		ph := pow.BlockHashLE(prev[:])
		copy(h[4:36], ph[:])
		binary.LittleEndian.PutUint32(h[68:72], tm)
		batch = append(batch, h)
		prev = h
	}
	if err := j.AppendHeaders(batch); err != nil {
		t.Fatal(err)
	}
	tip, _ = j.TipHeight()
	if got := headerTipStaleAfterFor(j, tip); got != headerTipStaleCeil {
		t.Fatalf("600s spacing window=%s want ceiling %s", got, headerTipStaleCeil)
	}
}
