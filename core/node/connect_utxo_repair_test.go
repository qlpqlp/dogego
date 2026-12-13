// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"testing"
)

func TestConnectErrNeedsUtxoReplay(t *testing.T) {
	if !connectErrNeedsUtxoReplay(errors.New("tx 1: bad-txns: inputs unavailable")) {
		t.Fatal("want inputs unavailable match")
	}
	if !connectErrNeedsUtxoReplay(errors.New("input 0: missing funding height")) {
		t.Fatal("missing funding height after interrupted flush needs utxo rewind")
	}
	if connectErrNeedsUtxoReplay(nil) {
		t.Fatal("nil")
	}
}

func TestNoteUtxoInputsUnavailableStreak(t *testing.T) {
	clearUtxoInputsUnavailableStreak()
	if n := noteUtxoInputsUnavailable(100); n != 1 {
		t.Fatalf("first=%d", n)
	}
	if n := noteUtxoInputsUnavailable(100); n != 2 {
		t.Fatalf("second=%d", n)
	}
	if n := noteUtxoInputsUnavailable(101); n != 1 {
		t.Fatalf("height change=%d", n)
	}
	clearUtxoInputsUnavailableStreak()
}

func TestCollectMissingPrevoutsInRangeNilSafe(t *testing.T) {
	if got := collectMissingPrevoutsInRange(nil, 1, utxoFundingLookaheadBlocks, 0); got != nil {
		t.Fatalf("nil store: %v", got)
	}
	need := []missingPrev{{vout: 1}}
	if got := widenScanWithLookahead(nil, 1, need); len(got) != 1 {
		t.Fatalf("widen without store must keep the current block's coins: %v", got)
	}
}

func TestFundingWantKeyOfMatchesMapKey(t *testing.T) {
	a := missingPrev{hash: [32]byte{1}, vout: 0}
	b := missingPrev{hash: [32]byte{2}, vout: 3}
	m := map[[32]byte][]missingPrev{a.hash: {a}, b.hash: {b}}
	if fundingWantKeyOf([]missingPrev{b, a}) != fundingWantKey(m) {
		t.Fatal("slice and map keys must match so resume and exhausted markers line up")
	}
	if fundingWantKeyOf([]missingPrev{a}) == fundingWantKeyOf([]missingPrev{a, b}) {
		t.Fatal("widened set must get its own key")
	}
}

func TestLowestMissingFundingCreateHeightNilSafe(t *testing.T) {
	if lowestMissingFundingCreateHeight(nil, 1) != -1 {
		t.Fatal("nil store")
	}
}

func TestResolveFundingScanFloor(t *testing.T) {
	if got := resolveFundingScanFloor(-1, 100, 40, true); got != 40 {
		t.Fatalf("disk resume=%d", got)
	}
	if got := resolveFundingScanFloor(20, 100, 40, true); got != 20 {
		t.Fatalf("memory floor wins=%d", got)
	}
	if got := resolveFundingScanFloor(-1, 100, 500, true); got != 101 {
		t.Fatalf("stale disk=%d", got)
	}
	if got := resolveFundingScanFloor(-1, 100, 0, false); got != 101 {
		t.Fatalf("no cursor=%d", got)
	}
	if got := resolveFundingScanFloor(0, 100, 0, true); got != 101 {
		t.Fatalf("finished scan must not block the next miss=%d", got)
	}
}

func TestFundingScanPosAndExhaustedMarker(t *testing.T) {
	dir := t.TempDir()
	if _, _, ok := readFundingScanPos(dir, 4579780, "abc"); ok {
		t.Fatal("missing file")
	}
	writeFundingScanPos(dir, 12, 98765, 4579780, "abc")
	fn, off, ok := readFundingScanPos(dir, 4579780, "abc")
	if !ok || fn != 12 || off != 98765 {
		t.Fatalf("pos fn=%d off=%d ok=%v", fn, off, ok)
	}
	if _, _, ok := readFundingScanPos(dir, 4579780, "other"); ok {
		t.Fatal("cursor for another missing set must be ignored")
	}
	if _, _, ok := readFundingScanPos(dir, 4579781, "abc"); ok {
		t.Fatal("cursor for another connect tip must be ignored")
	}
	if fundingScanExhausted(dir, 4579780, "abc") {
		t.Fatal("not exhausted yet")
	}
	markFundingScanExhausted(dir, 4579780, "abc")
	if !fundingScanExhausted(dir, 4579780, "abc") {
		t.Fatal("exhausted marker not read back")
	}
	if fundingScanExhausted(dir, 4579780, "def") || fundingScanExhausted(dir, 4579781, "abc") {
		t.Fatal("marker must match floor and missing set")
	}
}

func TestNoteFundingNotFoundOnce(t *testing.T) {
	if !noteFundingNotFoundOnce(777) {
		t.Fatal("first report")
	}
	if noteFundingNotFoundOnce(777) {
		t.Fatal("repeat must stay quiet")
	}
	if !noteFundingNotFoundOnce(778) {
		t.Fatal("new height reports again")
	}
}

func TestFundingScanFloorFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if _, ok := readFundingScanFloor(dir); ok {
		t.Fatal("missing file")
	}
	writeFundingScanFloor(dir, 3521658)
	writeFundingScanFloor(dir, 3520634)
	got, ok := readFundingScanFloor(dir)
	if !ok || got != 3520634 {
		t.Fatalf("got %d ok %v", got, ok)
	}
	removeFundingScanFloor(dir)
	if _, ok := readFundingScanFloor(dir); ok {
		t.Fatal("file left behind")
	}
	if fundingScanFloorFile("") != "" {
		t.Fatal("empty dir")
	}
}
