// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"os"
	"path/filepath"
	"testing"
)

func writeCgroupFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseCgroupRel(t *testing.T) {
	rel, v2, ok := parseCgroupRel("0::/system.slice/dogego.service\n")
	if !ok || !v2 || rel != "/system.slice/dogego.service" {
		t.Fatalf("v2: rel=%q v2=%v ok=%v", rel, v2, ok)
	}
	rel, v2, ok = parseCgroupRel("12:cpu,cpuacct:/user.slice\n4:memory:/user.slice/dogego.service\n")
	if !ok || v2 || rel != "/user.slice/dogego.service" {
		t.Fatalf("v1: rel=%q v2=%v ok=%v", rel, v2, ok)
	}
	// Unified hierarchy wins when both are present.
	rel, v2, ok = parseCgroupRel("2:memory:/legacy\n0::/system.slice/dogego.service\n")
	if !ok || !v2 || rel != "/system.slice/dogego.service" {
		t.Fatalf("hybrid: rel=%q v2=%v ok=%v", rel, v2, ok)
	}
	if _, _, ok := parseCgroupRel("1:name=systemd:/\n"); ok {
		t.Fatal("expected no memory controller")
	}
}

func TestCgroupMemoryHighBeatsPhysicalBudget(t *testing.T) {
	root := t.TempDir()
	svc := filepath.Join(root, "system.slice", "dogego.service")
	writeCgroupFile(t, root, "memory.max", "max\n")
	writeCgroupFile(t, svc, "memory.max", "8589934592\n")     // 8 GiB MemoryMax
	writeCgroupFile(t, svc, "memory.high", "6442450944\n")    // 6 GiB MemoryHigh
	writeCgroupFile(t, svc, "memory.current", "1073741824\n") // 1 GiB in use

	lim, cur, ok := cgroupMemoryIn(root, "/system.slice/dogego.service")
	if !ok {
		t.Fatal("expected a cgroup limit")
	}
	if lim != 6442450944 {
		t.Fatalf("limit: got %d want memory.high 6442450944", lim)
	}
	if cur != 1073741824 {
		t.Fatalf("current: got %d", cur)
	}
	if got := bytesToMB(lim); got != 6144 {
		t.Fatalf("limit MB: got %d want 6144", got)
	}
	if got := bytesToMB(cgroupAvailableBytes(lim, cur)); got != 5120 {
		t.Fatalf("available MB: got %d want 5120", got)
	}
}

func TestCgroupParentLimitIsTighter(t *testing.T) {
	root := t.TempDir()
	slice := filepath.Join(root, "system.slice")
	svc := filepath.Join(slice, "dogego.service")
	writeCgroupFile(t, slice, "memory.max", "4294967296\n") // 4 GiB on the parent
	writeCgroupFile(t, svc, "memory.max", "8589934592\n")
	lim, _, ok := cgroupMemoryIn(root, "/system.slice/dogego.service")
	if !ok || lim != 4294967296 {
		t.Fatalf("parent limit: ok=%v lim=%d", ok, lim)
	}
}

func TestCgroupUnlimitedSentinelsIgnored(t *testing.T) {
	root := t.TempDir()
	svc := filepath.Join(root, "user.slice")
	writeCgroupFile(t, svc, "memory.limit_in_bytes", "8589934592\n")
	writeCgroupFile(t, svc, "memory.soft_limit_in_bytes", "9223372036854771712\n")
	lim, _, ok := cgroupMemoryIn(root, "/user.slice")
	if !ok || lim != 8589934592 {
		t.Fatalf("v1 limit: ok=%v lim=%d", ok, lim)
	}
	if _, ok := parseCgroupBytes("max"); ok {
		t.Fatal("max should be unlimited")
	}
	if _, ok := parseCgroupBytes("0"); ok {
		t.Fatal("zero should be unlimited")
	}
}

func TestCgroupMissingLimit(t *testing.T) {
	root := t.TempDir()
	if _, _, ok := cgroupMemoryIn(root, "/no/such/service"); ok {
		t.Fatal("missing cgroup should not report a limit")
	}
	writeCgroupFile(t, root, "memory.max", "max\n")
	if _, _, ok := cgroupMemoryIn(root, "/"); ok {
		t.Fatal("unlimited root should not report a limit")
	}
}
