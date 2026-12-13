// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package store

import (
	"testing"
	"time"
)

func TestMemoryLeaseDropsStaleAndDead(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	alive := map[int]bool{10: true, 11: true}
	first, err := updateMemoryLeases(dir, MemoryLease{
		PID: 10, Network: "mainnet", Claim: 100, RSS: 50, UpdatedUnix: now.Unix(),
	}, now, func(pid int) bool { return alive[pid] })
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].Network != "mainnet" {
		t.Fatalf("first=%+v", first)
	}
	second, err := updateMemoryLeases(dir, MemoryLease{
		PID: 11, Network: "testnet", Claim: 80, RSS: 40, UpdatedUnix: now.Unix(),
	}, now, func(pid int) bool { return alive[pid] })
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 2 {
		t.Fatalf("two live processes, got %+v", second)
	}
	alive[10] = false
	third, err := updateMemoryLeases(dir, MemoryLease{
		PID: 11, Network: "testnet", Claim: 80, RSS: 40, UpdatedUnix: now.Add(time.Second).Unix(),
	}, now.Add(time.Second), func(pid int) bool { return alive[pid] })
	if err != nil {
		t.Fatal(err)
	}
	if len(third) != 1 || third[0].PID != 11 {
		t.Fatalf("dead mainnet must be dropped, got %+v", third)
	}
	later := now.Add(memoryLeaseStale + 5*time.Second)
	fourth, err := updateMemoryLeases(dir, MemoryLease{
		PID: 12, Network: "mainnet", Claim: 10, RSS: 10, UpdatedUnix: later.Unix(),
	}, later, func(pid int) bool { return pid == 12 || pid == 11 })
	if err != nil {
		t.Fatal(err)
	}
	if len(fourth) != 1 || fourth[0].PID != 12 {
		t.Fatalf("stale testnet must be dropped, got %+v", fourth)
	}
}
