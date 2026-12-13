// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

// newRevalidateFixture builds a RebootTestnet journal with `n` synthetic headers above
// genesis and test-only 200-byte body markers for every height in [0, n] (coverage
// bookkeeping only; nothing here is consensus data).
func newRevalidateFixture(t *testing.T, n int) (*BlockStoreCtx, *store.HeaderJournal, *store.RawBlockStore) {
	t.Helper()
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	appendFakeHeaderChain(t, j, g80[:], n)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw); err != nil {
		t.Fatal(err)
	}
	for h := int64(1); h <= int64(n); h++ {
		writeTestCoverageBodyFile(t, j, rs, h)
	}
	params, _ := chain.ParamsFor(chain.RebootTestnet)
	bs := NewBlockStoreCtx(j, nil, params, rs, nil, nil)
	return bs, j, rs
}

func removeTestCoverageBodyFile(t *testing.T, j *store.HeaderJournal, rs *store.RawBlockStore, h int64) {
	t.Helper()
	hdr, err := j.ReadHeaderAt(h)
	if err != nil {
		t.Fatal(err)
	}
	hash := pow.BlockHashLE(hdr)
	if err := os.Remove(filepath.Join(rs.Dir(), hex.EncodeToString(hash[:])+".bin")); err != nil {
		t.Fatal(err)
	}
}

// A body removed just under the cached tip lowers coverage to the hole; the probe
// window is what RevalidateContiguousTip inspects, never the whole chain.
func TestRevalidateContiguousTipShrinksToHoleInWindow(t *testing.T) {
	bs, j, rs := newRevalidateFixture(t, 40)
	bs.SeedContiguousTip(40)
	removeTestCoverageBodyFile(t, j, rs, 30)
	if got := bs.RevalidateContiguousTip(); got != 29 {
		t.Fatalf("contiguous=%d want 29 (hole at 30)", got)
	}
}

// Complete coverage stays where the cache says; the call must not reset to -1.
func TestRevalidateContiguousTipKeepsCompleteCoverage(t *testing.T) {
	bs, _, _ := newRevalidateFixture(t, 40)
	bs.SeedContiguousTip(40)
	if got := bs.RevalidateContiguousTip(); got != 40 {
		t.Fatalf("contiguous=%d want 40", got)
	}
}

// Unknown coverage (-1) seeds from genesis with bounded probes and then extends to the
// stored frontier with the mutex released between probes.
func TestRevalidateContiguousTipSeedsUnknownCache(t *testing.T) {
	bs, j, rs := newRevalidateFixture(t, 40)
	removeTestCoverageBodyFile(t, j, rs, 12)
	bs.ResetContiguousTip()
	if got := bs.RevalidateContiguousTip(); got != 11 {
		t.Fatalf("contiguous=%d want 11 (hole at 12)", got)
	}
}

// Stall recovery at a connect gap purges only a window above the frontier and then
// re-verifies coverage; both steps stay bounded and the hole is reflected.
func TestRecoverBodiesOnConnectGapFullLowersCoverageToHole(t *testing.T) {
	bs, j, rs := newRevalidateFixture(t, 40)
	bs.SeedContiguousTip(40)
	removeTestCoverageBodyFile(t, j, rs, 20)
	bs.recoverBodiesOnConnectGapFull(20)
	if got := bs.ContiguousRawHeight(); got != 19 {
		t.Fatalf("contiguous=%d want 19 after connect gap recovery at 20", got)
	}
}

// A per-request progress snapshot probes above the frontier only. With bodies complete
// through the tip there is nothing to report and no genesis walk.
func TestEnrichIBDProgressSnapshotBoundedProbe(t *testing.T) {
	bs, j, rs := newRevalidateFixture(t, 40)
	bs.SeedContiguousTip(40)
	snap := map[string]interface{}{}
	enrichIBDProgressSnapshot(snap, j, bs)
	if _, ok := snap["lowest_missing_height"]; ok {
		t.Fatalf("complete coverage must not report a missing height: %v", snap["lowest_missing_height"])
	}
	// Hole right above the frontier is the one the download cursor needs.
	removeTestCoverageBodyFile(t, j, rs, 31)
	bs.ClampContiguousToHeight(30)
	snap = map[string]interface{}{}
	enrichIBDProgressSnapshot(snap, j, bs)
	if low, _ := snap["lowest_missing_height"].(int64); low != 31 {
		t.Fatalf("lowest_missing_height=%v want 31", snap["lowest_missing_height"])
	}
}
