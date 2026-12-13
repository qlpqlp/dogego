// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import "testing"

func TestHeaderIBDProgress(t *testing.T) {
	if p := HeaderIBDProgress(9840, 5_900_000); p <= 0 || p > 0.01 {
		t.Fatalf("early header progress got %v want small positive", p)
	}
	if HeaderIBDProgress(5_900_000, 5_900_000) != 1 {
		t.Fatal("caught up to peer")
	}
}

func TestEffectiveIBDDisplayProgress_headersFirst(t *testing.T) {
	p := EffectiveIBDDisplayProgress(9840, -1, 5_900_000, true)
	if p < 0.001 {
		t.Fatalf("want header-based progress, got %v", p)
	}
}

func TestEffectiveIBDDisplayProgress_bodyWhenHeadersFarAhead(t *testing.T) {
	// Below assumevalid (~5.05M), prefer header progress so UI does not treat body IBD as owning the pipeline.
	pEarly := EffectiveIBDDisplayProgress(534_000, 616, 6_000_000, true)
	wantHdr := HeaderIBDProgress(534_000, 6_000_000)
	if pEarly != wantHdr {
		t.Fatalf("below assumevalid got %v want header progress %v", pEarly, wantHdr)
	}
	// Peer still ahead of local headers: keep showing header progress, not body %.
	p := EffectiveIBDDisplayProgress(5_100_000, 616, 6_000_000, true)
	wantHdr2 := HeaderIBDProgress(5_100_000, 6_000_000)
	if p != wantHdr2 {
		t.Fatalf("got %v want header progress %v while peer is still ahead", p, wantHdr2)
	}
	wantBody := BodyVerificationProgress(5_100_000, 616)
	pCaught := EffectiveIBDDisplayProgress(5_100_000, 616, 5_100_000, true)
	if pCaught != wantBody {
		t.Fatalf("caught-up peer got %v want body progress %v", pCaught, wantBody)
	}
}

func TestBodyIBDOwnsPipelineWaitsForAssumeValid(t *testing.T) {
	if BodyIBDOwnsPipeline(534_000, 616) {
		t.Fatal("below assumevalid height must not own pipeline")
	}
	if !BodyIBDOwnsPipeline(6_300_000, 616) {
		t.Fatal("past assumevalid with large body gap should own pipeline")
	}
	if BodyIBDOwnsPipelineVsNetwork(6_300_000, 616, 6_400_000) {
		t.Fatal("peer still ahead must not pause getheaders")
	}
	if BodyIBDOwnsPipelineVsNetwork(6_300_000, 616, 0) {
		t.Fatal("unknown peer height must not pause getheaders")
	}
	if !BodyIBDOwnsPipelineVsNetwork(6_300_000, 616, 6_300_000) {
		t.Fatal("caught-up peer with large body gap may own pipeline")
	}
}
