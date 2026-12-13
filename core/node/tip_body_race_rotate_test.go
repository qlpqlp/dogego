// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"
)

// Test-only: the near-tip body race must move on to peers that were not asked
// yet for the same hole, and only re-ask a quiet peer after tipBodyRaceRetry.
func TestPickTipRaceWritersRotatesToUnaskedPeers(t *testing.T) {
	s := &progressiveRawState{}
	ranked := []*MsgWriter{
		{PeerAddr: "a:1"}, {PeerAddr: "b:1"}, {PeerAddr: "c:1"},
		{PeerAddr: "d:1"}, {PeerAddr: "e:1"},
	}
	now := time.Now()
	first := s.pickTipRaceWriters(100, ranked, now)
	if len(first) != tipBodyRacePeers {
		t.Fatalf("first wave %d peers want %d", len(first), tipBodyRacePeers)
	}
	second := s.pickTipRaceWriters(100, ranked, now.Add(200*time.Millisecond))
	if len(second) != 2 || second[0].PeerAddr != "d:1" || second[1].PeerAddr != "e:1" {
		t.Fatalf("second wave should reach the unasked peers, got %v", addrsOf(second))
	}
	// Everyone asked recently: nothing to send yet.
	if third := s.pickTipRaceWriters(100, ranked, now.Add(400*time.Millisecond)); len(third) != 0 {
		t.Fatalf("third wave should be empty while all peers are within retry, got %v", addrsOf(third))
	}
	// After the retry window the oldest asks come back first.
	fourth := s.pickTipRaceWriters(100, ranked, now.Add(tipBodyRaceRetry+10*time.Millisecond))
	if len(fourth) != tipBodyRacePeers || fourth[0].PeerAddr != "a:1" {
		t.Fatalf("fourth wave should re-ask the oldest peers, got %v", addrsOf(fourth))
	}
	// A new hole resets the memory.
	fresh := s.pickTipRaceWriters(101, ranked, now.Add(tipBodyRaceRetry+20*time.Millisecond))
	if len(fresh) != tipBodyRacePeers || fresh[0].PeerAddr != "a:1" {
		t.Fatalf("new hole should start from the top, got %v", addrsOf(fresh))
	}
}

func addrsOf(ws []*MsgWriter) []string {
	out := make([]string, 0, len(ws))
	for _, w := range ws {
		out = append(out, w.PeerAddr)
	}
	return out
}
