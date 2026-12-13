// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"testing"
	"time"

	"dogego/pow"
	"dogego/store"
)

func TestBodyLeaseAllowsRaceOnlyAfterOverdue(t *testing.T) {
	s := &progressiveRawState{}
	var hash [32]byte
	hash[0] = 7

	s.mu.Lock()
	s.noteInFlightLocked(100, hash, 1)
	s.noteFrontierClaimLocked(100, 2)
	if got := s.frontierClaimCountLocked(100); got != 1 {
		s.mu.Unlock()
		t.Fatalf("fresh lease owners=%d want 1", got)
	}
	s.bodyLeases[100].claimedAt = time.Now().Add(-holeRaceWait - time.Millisecond)
	s.inFlightAt[100] = s.bodyLeases[100].claimedAt
	s.noteFrontierClaimLocked(100, 2)
	if got := s.frontierClaimCountLocked(100); got != 2 {
		s.mu.Unlock()
		t.Fatalf("overdue lease owners=%d want 2", got)
	}
	s.clearInFlightHeightLocked(100)
	if len(s.bodyLeases) != 0 || len(s.inFlight) != 0 {
		s.mu.Unlock()
		t.Fatal("completed body must release its canonical lease and projections")
	}
	s.mu.Unlock()
}

func TestDownloadedOutOfOrderBodyIsValidatedAndPersisted(t *testing.T) {
	dir := t.TempDir()
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 80)
	header[0] = 1
	raw := store.MakeTestBlockRaw(t, header)
	hash := pow.BlockHashLE(raw[:80])
	bs := &BlockStoreCtx{Raw: rs, contiguousTip: -1}

	if err := bs.StageDownloadedBlockAtHeight(hash, raw, 25); err != nil {
		t.Fatal(err)
	}
	if !rs.Has(hash) {
		t.Fatal("validated out-of-order body was not persisted")
	}
	if bs.DownloadStageHas(25) {
		t.Fatal("durably stored body must not remain in a second RAM ownership stage")
	}
	if got := bs.ContiguousRawHeight(); got >= 25 {
		t.Fatalf("out-of-order persistence incorrectly advanced contiguous tip to %d", got)
	}
}
