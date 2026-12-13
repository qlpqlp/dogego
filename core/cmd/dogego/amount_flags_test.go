// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import "testing"

func TestParseDOGEAmountFlag(t *testing.T) {
	for in, want := range map[string]int64{"0.01": 1_000_000, "0.001": 100_000, "1": 100_000_000, ".5": 50_000_000} {
		got, err := parseDOGEAmountFlag("dustlimit", in)
		if err != nil || got != want {
			t.Fatalf("%q: got %d err %v, want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "-1", "abc", "0.000000001", "1.2.3"} {
		if _, err := parseDOGEAmountFlag("dustlimit", bad); err == nil {
			t.Fatalf("%q: want error", bad)
		}
	}
}

func TestValidateDustLimits(t *testing.T) {
	if err := validateDustLimits(0, 500_000); err == nil {
		t.Fatal("discard below default dust limit must fail")
	}
	if err := validateDustLimits(400_000, 500_000); err != nil {
		t.Fatalf("discard above custom dust limit: %v", err)
	}
	if err := validateDustLimits(0, 0); err != nil {
		t.Fatalf("defaults: %v", err)
	}
}
