// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"sort"
	"sync"
)

// headerHeightTailMerge is how many appended headers stay in the exact tail
// map before they are folded into the sorted arrays.
const headerHeightTailMerge = 1 << 16

// headerHeightIndex maps block id to height for the whole header chain.
//
// A map[[32]byte]int64 cost about 375 MB on mainnet and helped keep 8 GB hosts
// at hard RAM pressure. Sorted 8-byte id prefixes with int32 heights cost 12
// bytes per header (about 77 MB), hold no pointers for GC to scan, and answer
// with a binary search. Callers confirm prefix hits against the stored header.
type headerHeightIndex struct {
	mu      sync.Mutex
	built   bool
	through int64
	keys    []uint64
	heights []int32
	tail    map[[32]byte]int64
}

func headerIDPrefix(id [32]byte) uint64 {
	return binary.LittleEndian.Uint64(id[:8])
}

func (x *headerHeightIndex) reset(capHint int64) {
	if capHint < 0 {
		capHint = 0
	}
	x.keys = make([]uint64, 0, capHint)
	x.heights = make([]int32, 0, capHint)
	x.tail = make(map[[32]byte]int64)
}

func (x *headerHeightIndex) appendUnsorted(id [32]byte, h int64) {
	x.keys = append(x.keys, headerIDPrefix(id))
	x.heights = append(x.heights, int32(h))
}

func (x *headerHeightIndex) addTail(id [32]byte, h int64) {
	if x.tail == nil {
		x.tail = make(map[[32]byte]int64)
	}
	x.tail[id] = h
}

type headerHeightSorter struct{ x *headerHeightIndex }

func (s headerHeightSorter) Len() int           { return len(s.x.keys) }
func (s headerHeightSorter) Less(i, k int) bool { return s.x.keys[i] < s.x.keys[k] }
func (s headerHeightSorter) Swap(i, k int) {
	s.x.keys[i], s.x.keys[k] = s.x.keys[k], s.x.keys[i]
	s.x.heights[i], s.x.heights[k] = s.x.heights[k], s.x.heights[i]
}

func (x *headerHeightIndex) sortBase() {
	sort.Sort(headerHeightSorter{x})
}

func (x *headerHeightIndex) maybeMergeTail() {
	if len(x.tail) < headerHeightTailMerge {
		return
	}
	for id, h := range x.tail {
		x.keys = append(x.keys, headerIDPrefix(id))
		x.heights = append(x.heights, int32(h))
	}
	x.tail = make(map[[32]byte]int64)
	x.sortBase()
}

// prefixCandidates returns heights whose id shares the 8-byte prefix of id.
func (x *headerHeightIndex) prefixCandidates(id [32]byte) []int64 {
	if !x.built {
		return nil
	}
	p := headerIDPrefix(id)
	i := sort.Search(len(x.keys), func(i int) bool { return x.keys[i] >= p })
	var out []int64
	for ; i < len(x.keys) && x.keys[i] == p; i++ {
		out = append(out, int64(x.heights[i]))
	}
	return out
}

func (x *headerHeightIndex) dropAbove(inclusive int64) {
	n := 0
	for i := range x.keys {
		if int64(x.heights[i]) <= inclusive {
			x.keys[n] = x.keys[i]
			x.heights[n] = x.heights[i]
			n++
		}
	}
	x.keys = x.keys[:n]
	x.heights = x.heights[:n]
	for id, h := range x.tail {
		if h > inclusive {
			delete(x.tail, id)
		}
	}
}
