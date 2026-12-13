// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"strings"
	"testing"

	"dogego/chain"
)

func TestBuildSoloAuxPowPassesCheckAuxPow(t *testing.T) {
	child := auxChildHeader80()
	aux, err := BuildSoloAuxPow(child, 1_500_000_000)
	if err != nil {
		t.Fatal(err)
	}
	dc := LookupConsensus(chain.MainnetDogecoin, 2_000_000)
	err = checkAuxPow(child, aux, dc)
	if err != nil && !strings.Contains(err.Error(), "aux parent pow") {
		t.Fatalf("solo auxpow must be structurally valid (got %v)", err)
	}
}

func TestBuildSoloAuxPowRejectsShortChild(t *testing.T) {
	if _, err := BuildSoloAuxPow([]byte{1, 2, 3}, 1); err == nil {
		t.Fatal("expected error")
	}
}
