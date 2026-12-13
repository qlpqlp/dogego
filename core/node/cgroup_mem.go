// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// cgroupUnlimitedBytes treats values at or above this as "no limit".
// cgroup v1 reports PAGE_COUNTER_MAX (about 2^63) for an unset memory.limit_in_bytes
// and memory.soft_limit_in_bytes. cgroup v2 uses the text "max".
const cgroupUnlimitedBytes = int64(1) << 60

// applyCgroupToTotalMB lowers a physical RAM reading to the process cgroup
// memory budget when memory.high or memory.max is tighter. lim <= 0 means
// no cgroup limit was found.
func applyCgroupToTotalMB(phys int64) int64 {
	lim := cgroupMemoryLimitMB()
	if lim > 0 && (phys <= 0 || lim < phys) {
		return lim
	}
	return phys
}

// applyCgroupToFreeMB lowers host free RAM to the headroom left under the
// cgroup limit (limit minus current usage when that is known).
func applyCgroupToFreeMB(hostFree int64) int64 {
	avail := cgroupMemoryAvailableMB()
	if avail >= 0 && (hostFree < 0 || avail < hostFree) {
		return avail
	}
	return hostFree
}

// cgroupMemoryNote is a startup log line when auto sizing will follow a cgroup
// limit instead of physical RAM. Empty when no tighter limit is set.
func cgroupMemoryNote() string {
	lim := cgroupMemoryLimitMB()
	if lim <= 0 {
		return ""
	}
	phys := hostTotalMemoryMB()
	if phys > 0 && lim >= phys {
		return ""
	}
	if phys > 0 {
		return fmt.Sprintf("cgroup memory limit %d MB (memory.high or memory.max) is below %d MB physical RAM; auto sizing uses the cgroup budget", lim, phys)
	}
	return fmt.Sprintf("cgroup memory limit %d MB (memory.high or memory.max); auto sizing uses that budget", lim)
}

func cgroupMemoryLimitMB() int64 {
	lim, _, ok := readSelfCgroupMemory()
	if !ok {
		return -1
	}
	return bytesToMB(lim)
}

func cgroupMemoryAvailableMB() int64 {
	lim, cur, ok := readSelfCgroupMemory()
	if !ok {
		return -1
	}
	return bytesToMB(cgroupAvailableBytes(lim, cur))
}

func bytesToMB(n int64) int64 {
	if n <= 0 {
		return -1
	}
	mb := n / (1024 * 1024)
	if mb <= 0 {
		return -1
	}
	return mb
}

func cgroupAvailableBytes(limit, current int64) int64 {
	if limit <= 0 {
		return -1
	}
	if current >= 0 && current < limit {
		return limit - current
	}
	return limit
}

func readSelfCgroupMemory() (limit, current int64, ok bool) {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return -1, -1, false
	}
	rel, v2, found := parseCgroupRel(string(b))
	if !found {
		return -1, -1, false
	}
	root := "/sys/fs/cgroup"
	if !v2 {
		root = "/sys/fs/cgroup/memory"
	}
	return cgroupMemoryIn(root, rel)
}

// parseCgroupRel returns the process cgroup path relative to the controller
// mount. v2 is true for the unified hierarchy (line "0::/path").
func parseCgroupRel(proc string) (rel string, v2 bool, ok bool) {
	var v1 string
	var sawV1 bool
	for _, line := range strings.Split(proc, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "0" && parts[1] == "" {
			return parts[2], true, true
		}
		ctrls := "," + parts[1] + ","
		if strings.Contains(ctrls, ",memory,") {
			v1 = parts[2]
			sawV1 = true
		}
	}
	if sawV1 {
		return v1, false, true
	}
	return "", false, false
}

// cgroupMemoryIn reads memory.high / memory.max (v2) and memory.limit_in_bytes /
// memory.soft_limit_in_bytes (v1) from rel under root, walking parent cgroups
// up to root. The tightest finite limit wins. current is usage at the leaf.
func cgroupMemoryIn(root, rel string) (limit, current int64, ok bool) {
	root = filepath.Clean(root)
	leaf := root
	rel = strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "/")
	if rel != "" && rel != "." {
		leaf = filepath.Join(root, filepath.FromSlash(rel))
	}
	if st, err := os.Stat(leaf); err != nil || !st.IsDir() {
		return -1, -1, false
	}
	limit = tightestCgroupLimit(leaf, root)
	if limit <= 0 {
		return -1, -1, false
	}
	return limit, readCgroupCurrent(leaf), true
}

func tightestCgroupLimit(leaf, root string) int64 {
	best := int64(-1)
	dir := filepath.Clean(leaf)
	root = filepath.Clean(root)
	names := []string{
		"memory.max",
		"memory.high",
		"memory.limit_in_bytes",
		"memory.soft_limit_in_bytes",
	}
	for {
		for _, name := range names {
			n, ok := readCgroupLimitFile(filepath.Join(dir, name))
			if !ok {
				continue
			}
			if best < 0 || n < best {
				best = n
			}
		}
		if dir == root || dir == filepath.Dir(dir) {
			break
		}
		dir = filepath.Dir(dir)
	}
	return best
}

func readCgroupCurrent(dir string) int64 {
	for _, name := range []string{"memory.current", "memory.usage_in_bytes"} {
		n, ok := readCgroupLimitFile(filepath.Join(dir, name))
		if ok {
			return n
		}
	}
	return -1
}

func readCgroupLimitFile(path string) (int64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	return parseCgroupBytes(string(b))
}

func parseCgroupBytes(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "max" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	if n >= uint64(cgroupUnlimitedBytes) {
		return 0, false
	}
	return int64(n), true
}
