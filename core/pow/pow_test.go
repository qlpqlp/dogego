// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package pow_test

import (
	"testing"

	"dogego/chain"
	"dogego/pow"
)

func TestGenesisBlockHash(t *testing.T) {
	h, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	got := pow.BlockHashHex(h[:])
	if got != chain.GenesisBlockHashHex {
		t.Fatalf("block hash: got %s want %s", got, chain.GenesisBlockHashHex)
	}
}

func TestDifficultyFromCompact(t *testing.T) {
	d, err := pow.DifficultyFromCompact(0x1e0ffff0)
	if err != nil {
		t.Fatal(err)
	}
	// Core GetDifficulty for the Dogecoin genesis/limit bits (0x1e0ffff0) is
	// 0x0000ffff/0x0ffff0 scaled 256^(29-30) = 0.000244140625 (the well-known
	// scrypt-chain minimum difficulty shown by explorers).
	if d <= 0 || d > 0.0002442 || d < 0.0002441 {
		t.Fatalf("unexpected difficulty %g want ≈0.000244140625 (Core scale)", d)
	}
	// Bitcoin difficulty-1 bits must map to exactly 1.
	if one, err := pow.DifficultyFromCompact(0x1d00ffff); err != nil || one != 1 {
		t.Fatalf("0x1d00ffff → %g (%v) want 1", one, err)
	}
	// Chain-relative ratio stays available separately.
	if r, err := pow.DifficultyFromPowLimit(0x1e0ffff0); err != nil || r < 0.99 || r > 1.01 {
		t.Fatalf("pow-limit ratio for limit bits = %g (%v) want ≈1", r, err)
	}
}
