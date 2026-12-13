// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"
	"sync"

	"dogego/pow"
)

// IBD asks "which block id sits at height N?" constantly: every claim-planning probe,
// every contiguous coverage step and every drain step. Answering it with
// ReadHeaderAt + BlockHashLE costs a SHA256d per probe and dominated claim planning
// once segment reads were cached. Keep the answers in RAM per header segment.
const headerHashCacheSegments = 64

// headerHashLookupLookback is how far back from the tip hash→height looks.
// Unknown block invs used to SHA256d every mainnet header (~6.3M) and froze getheaders.
const headerHashLookupLookback int64 = 100_000

type headerHashSegment struct {
	hashes [][32]byte
}

type headerHashCache struct {
	mu   sync.Mutex
	segs map[int64]*headerHashSegment
	used map[int64]uint64
	rev  map[[32]byte]int64
	tick uint64
}

func (c *headerHashCache) get(segStart int64, idx int) ([32]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seg, ok := c.segs[segStart]
	if !ok || idx >= len(seg.hashes) {
		return [32]byte{}, false
	}
	c.tick++
	c.used[segStart] = c.tick
	return seg.hashes[idx], true
}

func (c *headerHashCache) put(segStart int64, hashes [][32]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.segs == nil {
		c.segs = make(map[int64]*headerHashSegment, headerHashCacheSegments)
		c.used = make(map[int64]uint64, headerHashCacheSegments)
	}
	if c.rev == nil {
		c.rev = make(map[[32]byte]int64, headerHashCacheSegments*int(HeaderSegmentSize))
	}
	if _, exists := c.segs[segStart]; !exists && len(c.segs) >= headerHashCacheSegments {
		oldest := int64(-1)
		oldestTick := uint64(0)
		for start, tick := range c.used {
			if oldest < 0 || tick < oldestTick {
				oldest, oldestTick = start, tick
			}
		}
		if oldest >= 0 {
			if old := c.segs[oldest]; old != nil {
				for i, h := range old.hashes {
					ht := oldest + int64(i)
					if got, ok := c.rev[h]; ok && got == ht {
						delete(c.rev, h)
					}
				}
			}
			delete(c.segs, oldest)
			delete(c.used, oldest)
		}
	}
	c.tick++
	c.segs[segStart] = &headerHashSegment{hashes: hashes}
	c.used[segStart] = c.tick
	for i, h := range hashes {
		c.rev[h] = segStart + int64(i)
	}
}

func (c *headerHashCache) heightOf(hash [32]byte) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rev == nil {
		return 0, false
	}
	h, ok := c.rev[hash]
	return h, ok
}

func (c *headerHashCache) invalidate() {
	c.mu.Lock()
	c.segs = nil
	c.used = nil
	c.rev = nil
	c.mu.Unlock()
}

// HashAt returns the block id (LE) of the header at height.
//
// Equivalent to pow.BlockHashLE(ReadHeaderAt(height)) but caches whole segments, so an
// IBD claim walk across the download window costs one map lookup per height instead of
// a header read plus SHA256d.
func (j *HeaderJournal) HashAt(height int64) ([32]byte, error) {
	var zero [32]byte
	if j == nil {
		return zero, fmt.Errorf("nil header journal")
	}
	if height < 0 {
		return zero, fmt.Errorf("negative height %d", height)
	}
	segStart := (height / HeaderSegmentSize) * HeaderSegmentSize
	idx := int(height - segStart)
	if h, ok := j.hashCache.get(segStart, idx); ok {
		return h, nil
	}
	// Fill the segment this height belongs to, stopping at the tip.
	tip, err := j.TipHeight()
	if err != nil {
		return zero, err
	}
	if height > tip {
		return zero, fmt.Errorf("height %d out of range (tip %d)", height, tip)
	}
	last := segStart + HeaderSegmentSize - 1
	if last > tip {
		last = tip
	}
	hashes := make([][32]byte, 0, last-segStart+1)
	for h := segStart; h <= last; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			if h <= height {
				return zero, err
			}
			break
		}
		hashes = append(hashes, pow.BlockHashLE(h80))
	}
	if idx >= len(hashes) {
		return zero, fmt.Errorf("height %d out of range (tip %d)", height, tip)
	}
	j.hashCache.put(segStart, hashes)
	return hashes[idx], nil
}

func (j *HeaderJournal) warmHashCacheNearTip(lookback int64) {
	if j == nil {
		return
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return
	}
	if lookback <= 0 {
		lookback = headerHashLookupLookback
	}
	floor := tip - lookback
	if floor < 0 {
		floor = 0
	}
	seg := (floor / HeaderSegmentSize) * HeaderSegmentSize
	for seg <= tip {
		_, _ = j.HashAt(seg)
		next := seg + HeaderSegmentSize
		if next <= seg {
			break
		}
		seg = next
	}
	_, _ = j.HashAt(tip)
}

// HasHeaderHashNearTip is true when hashLE is the genesis header or sits within
// lookback heights of the tip. Unknown hashes return false without scanning the
// rest of the journal (inv tip-follow hot path).
func (j *HeaderJournal) HasHeaderHashNearTip(hashLE [32]byte, lookback int64) bool {
	if j == nil {
		return false
	}
	if lookback <= 0 {
		lookback = 2 * HeaderSegmentSize
	}
	if _, ok := j.hashCache.heightOf(hashLE); ok {
		return true
	}
	j.warmHashCacheNearTip(lookback)
	if _, ok := j.hashCache.heightOf(hashLE); ok {
		return true
	}
	if g, err := j.HashAt(0); err == nil && g == hashLE {
		return true
	}
	return false
}

// InvalidateHashCache drops cached block ids (reorg / truncate changed the header chain).
func (j *HeaderJournal) InvalidateHashCache() {
	if j == nil {
		return
	}
	j.hashCache.invalidate()
}

// DropReadCaches forgets cached block ids, segment bytes and the tip height so
// the next reads come from the header files.
func (j *HeaderJournal) DropReadCaches() {
	if j == nil {
		return
	}
	j.hashCache.invalidate()
	if j.seg != nil {
		j.seg.invalidateSegCache()
	}
	j.refreshCountCache()
}
