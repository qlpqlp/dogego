// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"crypto/sha256"
	"encoding/binary"
	"sort"
)

// Core addrman bucket counts (src/addrman.h): 256 tried x 64 slots, 1024 new x 64 slots.
const (
	addrTriedBucketCount = 256
	addrNewBucketCount   = 1024
	addrBucketSlotCap    = 64
)

func addrBucketHash(addr string) uint64 {
	sum := sha256.Sum256([]byte(addr))
	return binary.LittleEndian.Uint64(sum[:8])
}

func (b *AddrBook) assignBucketsLocked(r *AddrRecord, sourceHost string) {
	if b == nil || r == nil {
		return
	}
	assignAddrBucketsWithKey(b.nKey, r, sourceHost)
	if r.isTried() {
		b.placeTriedSlotLocked(r)
		return
	}
	if len(r.NewRefs) == 0 {
		b.placeNewRefLocked(r, sourceHost, true)
	} else {
		r.syncPrimaryNewBucket()
	}
}

func (b *AddrBook) backfillBucketsLocked() {
	for _, rec := range b.by {
		if rec == nil {
			continue
		}
		if rec.isTried() {
			if rec.TriedSlot < 0 || rec.TriedBucket < 0 {
				b.assignBucketsLocked(rec, "")
			}
			continue
		}
		if len(rec.NewRefs) == 0 {
			b.assignBucketsLocked(rec, "")
		} else {
			rec.syncPrimaryNewBucket()
		}
	}
}

// demoteTriedForCapLocked demotes one tried entry using Core-style bucket spread (fullest tried bucket, oldest LastSeen).
func (b *AddrBook) demoteTriedForCapLocked() {
	counts := make([]int, addrTriedBucketCount)
	var oldestByBucket [addrTriedBucketCount]struct {
		addr string
		seen int64
	}
	for addr, rec := range b.by {
		if rec == nil || !rec.isTried() {
			continue
		}
		if rec.TriedBucket < 0 || rec.TriedBucket >= addrTriedBucketCount {
			b.assignBucketsLocked(rec, "")
		}
		bk := rec.TriedBucket
		counts[bk]++
		o := oldestByBucket[bk]
		if o.addr == "" || rec.LastSeen < o.seen {
			oldestByBucket[bk] = struct {
				addr string
				seen int64
			}{addr: addr, seen: rec.LastSeen}
		}
	}
	targetBucket := -1
	maxCount := 0
	for i, n := range counts {
		if n > maxCount {
			maxCount = n
			targetBucket = i
		}
	}
	if targetBucket < 0 {
		return
	}
	drop := oldestByBucket[targetBucket].addr
	if drop == "" {
		return
	}
	rec := b.by[drop]
	if rec.TriedSlot >= 0 {
		b.clearTriedOccLocked(rec.TriedBucket, rec.TriedSlot, rec.Addr)
	}
	rec.Tried = false
	rec.TriedSlot = -1
	rec.Successes = 0
	rec.Attempts = 0
	b.placeNewRefLocked(rec, "", true)
}

func (b *AddrBook) removeAddrLocked(addr string) {
	if rec := b.by[addr]; rec != nil {
		b.clearAllOccForLocked(rec)
	}
	for i, a := range b.order {
		if a == addr {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
	delete(b.by, addr)
}

// addrBucketEntry is one bucket member collected for oldest-first eviction.
type addrBucketEntry struct {
	addr string
	slot int
	seen int64
}

func sortAddrBucketEntriesOldestFirst(entries []addrBucketEntry) {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].seen < entries[j].seen })
}

func newRefsInBucket(rec *AddrRecord, bucket int) int {
	n := 0
	for _, ref := range rec.NewRefs {
		if ref.Bucket == bucket {
			n++
		}
	}
	return n
}

// trimNewBucketLocked removes oldest new-table slot refs until at most maxKeep remain in bucket.
// The bucket is read from the slot occupancy map (Core vvNew), not a pass over
// every record: that pass ran per learned addr and was 32% of node CPU live.
func (b *AddrBook) trimNewBucketLocked(bucket, maxKeep int) {
	if len(b.newSlotOcc) == 0 {
		return
	}
	entries := make([]addrBucketEntry, 0, addrBucketSlotCap)
	for slot := 0; slot < addrBucketSlotCap; slot++ {
		addr, ok := b.newSlotOcc[addrSlotKey(bucket, slot)]
		if !ok || addr == "" {
			continue
		}
		rec := b.by[addr]
		if rec == nil || rec.isTried() {
			continue
		}
		entries = append(entries, addrBucketEntry{addr: addr, slot: slot, seen: rec.LastSeen})
	}
	b.evictNewBucketLocked(bucket, entries, maxKeep)
}

// evictNewBucketLocked drops the oldest refs in entries (every new ref in bucket)
// until at most maxKeep remain. The scan is done by the caller once, so the
// AddrBook lock is never held for a full-book pass per evicted ref.
func (b *AddrBook) evictNewBucketLocked(bucket int, entries []addrBucketEntry, maxKeep int) {
	count := len(entries)
	if count <= maxKeep {
		return
	}
	sortAddrBucketEntriesOldestFirst(entries)
	for _, e := range entries {
		if count <= maxKeep {
			return
		}
		rec := b.by[e.addr]
		if rec == nil || rec.isTried() {
			continue
		}
		before := newRefsInBucket(rec, bucket)
		if before == 0 {
			continue
		}
		b.removeNewRefLocked(rec, bucket, e.slot)
		count -= before - newRefsInBucket(rec, bucket)
		if rec.newRefCount() == 0 {
			b.removeAddrLocked(e.addr)
		}
	}
}

// trimTriedBucketLocked demotes oldest tried entries until at most maxKeep remain in bucket.
func (b *AddrBook) trimTriedBucketLocked(bucket, maxKeep int) {
	var entries []addrBucketEntry
	for addr, rec := range b.by {
		if rec == nil || !rec.isTried() || rec.TriedBucket != bucket || rec.TriedSlot < 0 {
			continue
		}
		entries = append(entries, addrBucketEntry{addr: addr, slot: rec.TriedSlot, seen: rec.LastSeen})
	}
	b.evictTriedBucketLocked(bucket, entries, maxKeep)
}

func (b *AddrBook) evictTriedBucketLocked(bucket int, entries []addrBucketEntry, maxKeep int) {
	count := len(entries)
	if count <= maxKeep {
		return
	}
	sortAddrBucketEntriesOldestFirst(entries)
	for _, e := range entries {
		if count <= maxKeep {
			return
		}
		rec := b.by[e.addr]
		if rec == nil || !rec.isTried() || rec.TriedBucket != bucket || rec.TriedSlot < 0 {
			continue
		}
		b.clearTriedOccLocked(rec.TriedBucket, rec.TriedSlot, rec.Addr)
		rec.Tried = false
		rec.TriedSlot = -1
		b.placeNewRefLocked(rec, "", true)
		count--
	}
}

func (b *AddrBook) enforceNewBucketSlotCapLocked(bucket int) {
	b.trimNewBucketLocked(bucket, addrBucketSlotCap-1)
}

func (b *AddrBook) enforceTriedBucketSlotCapLocked(bucket int) {
	b.trimTriedBucketLocked(bucket, addrBucketSlotCap-1)
}

func (b *AddrBook) enforceAllBucketSlotCapsLocked() {
	for _, rec := range b.by {
		if rec == nil {
			continue
		}
		if rec.isTried() {
			if rec.TriedBucket < 0 || rec.TriedBucket >= addrTriedBucketCount || rec.TriedSlot < 0 {
				b.assignBucketsLocked(rec, "")
			}
			continue
		}
		if len(rec.NewRefs) == 0 {
			b.assignBucketsLocked(rec, "")
		}
	}
	newByBucket := make(map[int][]addrBucketEntry)
	for addr, rec := range b.by {
		if rec == nil || rec.isTried() {
			continue
		}
		for _, ref := range rec.NewRefs {
			newByBucket[ref.Bucket] = append(newByBucket[ref.Bucket], addrBucketEntry{addr: addr, slot: ref.Slot, seen: rec.LastSeen})
		}
	}
	for bk, entries := range newByBucket {
		b.evictNewBucketLocked(bk, entries, addrBucketSlotCap)
	}
	triedByBucket := make(map[int][]addrBucketEntry)
	for addr, rec := range b.by {
		if rec == nil || !rec.isTried() || rec.TriedSlot < 0 {
			continue
		}
		triedByBucket[rec.TriedBucket] = append(triedByBucket[rec.TriedBucket], addrBucketEntry{addr: addr, slot: rec.TriedSlot, seen: rec.LastSeen})
	}
	for bk, entries := range triedByBucket {
		b.evictTriedBucketLocked(bk, entries, addrBucketSlotCap)
	}
}
