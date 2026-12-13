// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// GetInFileOrder returns one body per hash, in the same order as hashes.
// The reads themselves run in blk-file and offset order. Parallel IBD appends
// blocks as they arrive, so a height walk that Reads each hash in turn bounces
// around the files. Sorting the window is how catch-up walks each file forward
// without rewriting the archive.
func (s *RawBlockStore) GetInFileOrder(hashes [][32]byte) ([][]byte, error) {
	if s == nil || len(hashes) == 0 {
		return nil, nil
	}
	type item struct {
		i   int
		h   [32]byte
		loc blockLocator
		ok  bool
	}
	items := make([]item, len(hashes))
	order := make([]int, 0, len(hashes))
	for i, h := range hashes {
		loc, ok, err := s.lookupBlockLocator(h)
		if err != nil {
			return nil, err
		}
		bundled := ok && loc.FileNum != perFileLocatorNum && loc.RecordLen > 0
		items[i] = item{i: i, h: h, loc: loc, ok: bundled}
		if bundled {
			order = append(order, i)
		}
	}
	sort.Slice(order, func(a, b int) bool {
		ia, ib := items[order[a]], items[order[b]]
		if ia.loc.FileNum != ib.loc.FileNum {
			return ia.loc.FileNum < ib.loc.FileNum
		}
		return ia.loc.Offset < ib.loc.Offset
	})
	out := make([][]byte, len(hashes))
	for i := 0; i < len(order); {
		it := items[order[i]]
		end := it.loc.Offset + uint64(it.loc.RecordLen)
		j := i + 1
		for j < len(order) {
			nxt := items[order[j]]
			if nxt.loc.FileNum != it.loc.FileNum || nxt.loc.Offset != end {
				break
			}
			end = nxt.loc.Offset + uint64(nxt.loc.RecordLen)
			j++
		}
		if j == i+1 {
			b, err := s.readBundledCached(it.loc, it.h)
			if err != nil {
				return nil, err
			}
			out[it.i] = b
			i = j
			continue
		}
		span := int(end - it.loc.Offset)
		buf, err := s.readBundledRange(it.loc.FileNum, int64(it.loc.Offset), span)
		if err != nil {
			return nil, err
		}
		base := it.loc.Offset
		for k := i; k < j; k++ {
			rec := items[order[k]]
			off := int(rec.loc.Offset - base)
			n := int(rec.loc.RecordLen)
			if off < 0 || n < 0 || off+n > len(buf) {
				return nil, fmt.Errorf("block span does not cover record at file %d offset %d", rec.loc.FileNum, rec.loc.Offset)
			}
			b, derr := decodeBlockRecord(buf[off:off+n], rec.h)
			if derr != nil {
				return nil, derr
			}
			out[rec.i] = b
		}
		i = j
	}
	for i := range items {
		if out[i] != nil || items[i].ok {
			continue
		}
		b, err := s.Get(hashes[i])
		if err != nil {
			if missingBlockErr(err) {
				continue
			}
			return nil, err
		}
		out[i] = b
	}
	return out, nil
}

func missingBlockErr(err error) bool {
	if err == nil {
		return false
	}
	if os.IsNotExist(err) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "block not in store") || strings.Contains(msg, "not found")
}
