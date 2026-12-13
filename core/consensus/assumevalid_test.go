// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"dogego/pow"
)

type stubJournal struct {
	heights map[string]int64
	tip     int64
}

func (s stubJournal) HeightByDisplayHash(hex string) (int64, error) {
	if h, ok := s.heights[strings.ToLower(hex)]; ok {
		return h, nil
	}
	return 0, fmt.Errorf("not found")
}

func (s stubJournal) TipHeight() (int64, error)          { return s.tip, nil }
func (s stubJournal) ReadHeaderAt(int64) ([]byte, error) { return nil, fmt.Errorf("stub") }

func TestAssumeValidScriptChecks(t *testing.T) {
	hex := DefaultAssumeValidHex("mainnet")
	a := NewAssumeValid("mainnet", hex)
	j := stubJournal{heights: map[string]int64{hex: 6_205_500}, tip: 6_255_500}
	if err := a.Resolve(j); err != nil {
		t.Fatal(err)
	}
	a.SetHeaderTip(6_255_500)
	if !a.ScriptChecksEnabled(6_205_501) {
		t.Fatal("above assume height want scripts")
	}
	if a.ScriptChecksEnabled(6_204_500) {
		t.Fatal("deep history want skip")
	}
	if !a.ScriptChecksEnabled(6_254_500) {
		t.Fatal("tip window want scripts")
	}
}

type scanJournal struct {
	stubJournal
	at    map[int64][]byte
	scans int
}

func (s *scanJournal) ReadHeaderAt(h int64) ([]byte, error) {
	if b, ok := s.at[h]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("missing %d", h)
}

func (s *scanJournal) HeightByDisplayHash(hex string) (int64, error) {
	s.scans++
	return s.stubJournal.HeightByDisplayHash(hex)
}

func TestPinKnownHeightMismatchDoesNotScan(t *testing.T) {
	j := &scanJournal{at: map[int64][]byte{DefaultAssumeValidHeight("mainnet"): bytes.Repeat([]byte{2}, 80)}}
	a := NewAssumeValid("mainnet", "")
	if a.PinKnownHeight(j) {
		t.Fatal("mismatched header was pinned")
	}
	if j.scans != 0 {
		t.Fatalf("chain scan %d", j.scans)
	}
	if a.Resolved() {
		t.Fatal("resolved")
	}
}

func TestPinHeaderAtSkipsScriptsWithoutScan(t *testing.T) {
	hdr := bytes.Repeat([]byte{0x11}, 80)
	a := NewAssumeValid("mainnet", pow.BlockHashHex(hdr))
	j := &scanJournal{at: map[int64][]byte{42: hdr}}
	if !a.pinHeaderAt(j, 42) {
		t.Fatal("pin")
	}
	if j.scans != 0 {
		t.Fatalf("chain scan %d", j.scans)
	}
	if a.Height() != 42 {
		t.Fatalf("height %d", a.Height())
	}
	a.SetHeaderTip(1_000_000)
	if a.ScriptChecksEnabled(10) {
		t.Fatal("buried block still runs scripts")
	}
	if !a.ScriptChecksEnabled(43) {
		t.Fatal("above assume-valid must run scripts")
	}
}

func TestAssumeValidVerifyAll(t *testing.T) {
	a := NewAssumeValid("mainnet", "0")
	if !a.ScriptChecksEnabled(100) {
		t.Fatal("0 disables skip")
	}
}
