// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"dogego/pow"
)

// RepairBlockFiltersReport summarizes a filter backfill pass.
type RepairBlockFiltersReport struct {
	BlocksIndexed int
}

// BlockFilterIndexer builds and stores a basic filter for one block.
type BlockFilterIndexer func(hashLE [32]byte, blockRaw []byte) error

// RepairBlockFiltersIfLag builds missing filters when filter files trail raw block count.
func RepairBlockFiltersIfLag(j *HeaderJournal, chainDir string, minRawBlocks int, index BlockFilterIndexer) (RepairBlockFiltersReport, bool, error) {
	return RepairBlockFiltersIfLagWithStore(j, chainDir, nil, nil, minRawBlocks, index)
}

// RepairBlockFiltersIfLagWithStore builds missing filters when filter files trail raw block count,
// reusing open RawBlockStore and BlockFilterIndex handles when available.
func RepairBlockFiltersIfLagWithStore(j *HeaderJournal, chainDir string, raw *RawBlockStore, filters *BlockFilterIndex, minRawBlocks int, index BlockFilterIndexer) (RepairBlockFiltersReport, bool, error) {
	var empty RepairBlockFiltersReport
	if j == nil || index == nil {
		return empty, false, nil
	}
	if raw == nil {
		var err error
		raw, err = OpenRawBlockStore(chainDir)
		if err != nil {
			return empty, false, err
		}
		defer raw.Close()
	}
	rawN, err := raw.Count()
	if err != nil || rawN < minRawBlocks {
		return empty, false, err
	}
	if filters == nil {
		var err error
		filters, err = OpenBlockFilterIndex(chainDir)
		if err != nil {
			return empty, false, err
		}
	}
	filterN, err := filters.Count()
	if err != nil {
		return empty, false, err
	}
	if filterN >= rawN {
		return empty, false, nil
	}
	rep, err := RepairBlockFiltersFromRaw(j, raw, filters, index)
	if err != nil {
		return empty, false, err
	}
	return rep, true, nil
}

// RepairBlockFiltersFromRaw builds filters for every raw block in journal order (genesis..tip).
func RepairBlockFiltersFromRaw(j *HeaderJournal, raw *RawBlockStore, filters *BlockFilterIndex, index BlockFilterIndexer) (RepairBlockFiltersReport, error) {
	return indexBlockFiltersFromRaw(j, raw, filters, index, true)
}

// RepairBlockFiltersThrough fills missing filters at heights 0..through only. A
// running node passes the filter catch-up watermark: above it the catch-up worker
// builds filters in chain order, and a full-chain repair pass there re-read every
// stored body on each sweep while duplicating that work.
func RepairBlockFiltersThrough(j *HeaderJournal, raw *RawBlockStore, filters *BlockFilterIndex, through int64, index BlockFilterIndexer) (RepairBlockFiltersReport, error) {
	if through < 0 {
		return RepairBlockFiltersReport{}, nil
	}
	return indexBlockFiltersFromRawBounded(j, raw, filters, index, true, 0, through)
}

// RebuildBlockFiltersFromRaw re-encodes every stored block filter (e.g. after SipHash or GCS fixes).
func RebuildBlockFiltersFromRaw(j *HeaderJournal, raw *RawBlockStore, filters *BlockFilterIndex, index BlockFilterIndexer) (RepairBlockFiltersReport, error) {
	return indexBlockFiltersFromRaw(j, raw, filters, index, false)
}

func indexBlockFiltersFromRaw(j *HeaderJournal, raw *RawBlockStore, filters *BlockFilterIndex, index BlockFilterIndexer, skipExisting bool) (RepairBlockFiltersReport, error) {
	return indexBlockFiltersFromRawBounded(j, raw, filters, index, skipExisting, 0, -1)
}

// indexBlockFiltersFromRawBounded indexes missing filters up to contiguous stored bodies (not header tip during IBD).
// maxIndexed <= 0 means no cap; endCap < 0 means no height cap.
func indexBlockFiltersFromRawBounded(j *HeaderJournal, raw *RawBlockStore, filters *BlockFilterIndex, index BlockFilterIndexer, skipExisting bool, maxIndexed int, endCap int64) (RepairBlockFiltersReport, error) {
	var rep RepairBlockFiltersReport
	if j == nil || raw == nil || filters == nil || index == nil {
		return rep, nil
	}
	end, err := j.TipHeight()
	if err != nil {
		return rep, err
	}
	if cont, err := ContiguousRawBodyHeight(j, raw); err == nil && cont >= 0 && cont < end {
		end = cont
	}
	if endCap >= 0 && endCap < end {
		end = endCap
	}
	start := int64(0)
	if skipExisting {
		if c := filters.repairFrom.Load(); c != nil && c.next > 0 && c.next <= end+1 {
			if h80, err := j.ReadHeaderAt(c.next - 1); err == nil && pow.BlockHashLE(h80) == c.prevHash {
				start = c.next
			}
		}
	}
	// Heights that failed stay unchecked so the next pass retries them.
	firstUnchecked := int64(-1)
	h := start
	for ; h <= end; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil {
			if firstUnchecked < 0 {
				firstUnchecked = h
			}
			continue
		}
		id := pow.BlockHashLE(h80)
		if skipExisting && filters.Has(id) {
			continue
		}
		payload, err := raw.Get(id)
		if err != nil {
			if firstUnchecked < 0 {
				firstUnchecked = h
			}
			continue
		}
		if err := index(id, payload); err != nil {
			if firstUnchecked < 0 {
				firstUnchecked = h
			}
			continue
		}
		rep.BlocksIndexed++
		if maxIndexed > 0 && rep.BlocksIndexed >= maxIndexed {
			h++
			break
		}
	}
	if skipExisting {
		next := h
		if firstUnchecked >= 0 {
			next = firstUnchecked
		}
		var c *filterRepairCursor
		if next > 0 {
			if h80, err := j.ReadHeaderAt(next - 1); err == nil {
				c = &filterRepairCursor{next: next, prevHash: pow.BlockHashLE(h80)}
			}
		}
		filters.repairFrom.Store(c)
	}
	return rep, nil
}
