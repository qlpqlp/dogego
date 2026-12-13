// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import (
	"fmt"
	"strconv"
	"strings"

	"dogego/consensus"
)

// parseDOGEAmountFlag parses a Core ParseMoney-style DOGE amount ("0.01") into koinu.
func parseDOGEAmountFlag(name, s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("-%s: empty amount", name)
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 8 {
		return 0, fmt.Errorf("-%s: invalid amount %q (max 8 decimals)", name, s)
	}
	frac += strings.Repeat("0", 8-len(frac))
	w, err := strconv.ParseUint(whole, 10, 63)
	if err != nil {
		return 0, fmt.Errorf("-%s: invalid amount %q", name, s)
	}
	f, err := strconv.ParseUint(frac, 10, 63)
	if err != nil {
		return 0, fmt.Errorf("-%s: invalid amount %q", name, s)
	}
	const koinuPerDOGE = 100_000_000
	const maxDOGE = 10_000_000_000
	if w > maxDOGE {
		return 0, fmt.Errorf("-%s: amount out of range", name)
	}
	return int64(w*koinuPerDOGE + f), nil
}

// validateDustLimits matches Core init: -discardthreshold must be at least the soft dust limit
// (koinu; 0 = default).
func validateDustLimits(softDust, discard int64) error {
	if discard <= 0 {
		return nil
	}
	if softDust <= 0 {
		softDust = consensus.DefaultSoftDustLimitKoinu
	}
	if discard < softDust {
		return fmt.Errorf("invalid -discardthreshold %d koinu: must be at least the dust limit of %d koinu to prevent stuck transactions", discard, softDust)
	}
	return nil
}
