// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package mining

import "testing"

func TestNoteHashesSnapshot(t *testing.T) {
	_, beforeTotal, beforeFound := Snapshot()
	NoteHashes(1_000_000)
	NoteBlockFound()
	hr, total, found := Snapshot()
	if total < beforeTotal+1_000_000 {
		t.Fatalf("total=%d want >= %d", total, beforeTotal+1_000_000)
	}
	if found < beforeFound+1 {
		t.Fatalf("found=%d want >= %d", found, beforeFound+1)
	}
	if hr <= 0 {
		t.Fatal("expected positive hashrate after NoteHashes")
	}
}
