// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dogego/pow"
	"dogego/store"
)

// ChainWorkCache answers cumulative chain work (Core CBlockIndex::nChainWork)
// for any height in the header journal.
//
// Core and btcd keep nChainWork / workSum on every block index entry, built
// from the parent when the header is accepted. DogeGo stores headers in a flat
// journal, so the cache keeps a checkpoint every chainWorkMarkSpan heights:
// the block hash at that height and the work through it. Any height costs one
// checkpoint plus at most one span of sequential header reads.
//
// Checkpoints are persisted (chainwork.marks) and checked against the journal
// block hash before use. A header rewind only drops checkpoints above the
// fork, detected through HeaderJournal.RewindGeneration, so no rewind path can
// leave stale work behind and no restart rereads the whole chain.
type ChainWorkCache struct {
	mu     sync.RWMutex
	marks  []chainWorkMark
	rewind uint64 // journal RewindGeneration the marks were last checked at
	synced bool
	ready  bool
	tip    chainWorkMemo
	recent chainWorkMemo

	// buildMu serializes mark extension, validation and persistence.
	buildMu sync.Mutex
	path    string
	loaded  bool
	saved   int
}

type chainWorkMark struct {
	hash [32]byte // block hash (LE) at height (i+1)*span-1
	work *big.Int // cumulative work 0..that height
}

type chainWorkMemo struct {
	height int64
	work   *big.Int
	rewind uint64
}

const (
	chainWorkMarkSpan = 2000
	// chainWorkBuildChunk bounds how long one mark extension holds buildMu.
	chainWorkBuildChunk = 256
	// chainWorkSaveEvery persists after this many new marks (and after warm).
	chainWorkSaveEvery = 16
	chainWorkMarksFile = "chainwork.marks"
)

var chainWorkMarksMagic = [8]byte{'D', 'G', 'C', 'W', 'M', 'R', 'K', '1'}

// NewChainWorkCache returns an empty cache; call Warm after the header journal is opened.
func NewChainWorkCache() *ChainWorkCache {
	return &ChainWorkCache{tip: chainWorkMemo{height: -1}, recent: chainWorkMemo{height: -1}}
}

// headerProof is Core GetBlockProof: invalid or zero targets count as no work
// instead of aborting the whole chain sum.
func headerProof(h80 []byte) *big.Int {
	if len(h80) < 80 {
		return new(big.Int)
	}
	w, err := pow.BlockProofFromBits(binary.LittleEndian.Uint32(h80[72:76]))
	if err != nil || w == nil {
		return new(big.Int)
	}
	return w
}

// proofSummer adds header proofs, reusing the last result when nBits repeats.
type proofSummer struct {
	bits uint32
	w    *big.Int
	ok   bool
}

func (p *proofSummer) add(sum *big.Int, h80 []byte) {
	bits := binary.LittleEndian.Uint32(h80[72:76])
	if !p.ok || bits != p.bits {
		p.bits, p.w, p.ok = bits, headerProof(h80), true
	}
	sum.Add(sum, p.w)
}

// Warm loads persisted marks, drops any above a header rewind, and extends
// them to the journal tip in the background.
func (c *ChainWorkCache) Warm(j *store.HeaderJournal) {
	if c == nil || j == nil {
		return
	}
	go func() {
		tip, err := j.TipHeight()
		if err != nil || tip < 0 {
			return
		}
		c.buildMu.Lock()
		c.loadLocked(j)
		c.validateLocked(j, j.RewindGeneration())
		c.buildMu.Unlock()
		for {
			if err := c.ensureMarks(j, (tip+1)/chainWorkMarkSpan, chainWorkBuildChunk); err != nil {
				return
			}
			c.mu.RLock()
			n := int64(len(c.marks))
			c.mu.RUnlock()
			if n >= (tip+1)/chainWorkMarkSpan {
				break
			}
		}
		if _, ok := c.LookupThrough(j, tip); !ok {
			return
		}
		c.buildMu.Lock()
		c.saveLocked()
		c.buildMu.Unlock()
		c.mu.Lock()
		c.ready = true
		c.mu.Unlock()
	}()
}

// Invalidate forgets memoized tip work. Marks stay: they are checked against
// journal block hashes, so only those above a rewind are dropped.
func (c *ChainWorkCache) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.synced = false
	c.tip = chainWorkMemo{height: -1}
	c.recent = chainWorkMemo{height: -1}
	c.mu.Unlock()
}

// Extend adds work for a batch appended at the new journal tip.
func (c *ChainWorkCache) Extend(prevTip, newTip int64, batchWork *big.Int) {
	if c == nil || batchWork == nil || newTip < prevTip {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tip.work == nil || c.tip.height != prevTip {
		c.tip = chainWorkMemo{height: -1}
		return
	}
	c.tip = chainWorkMemo{
		height: newTip,
		work:   new(big.Int).Add(c.tip.work, batchWork),
		rewind: c.tip.rewind,
	}
}

// LookupThrough returns cumulative work for heights 0..through. It misses only
// when through is above the header tip or the journal cannot be read.
func (c *ChainWorkCache) LookupThrough(j *store.HeaderJournal, through int64) (*big.Int, bool) {
	if c == nil || j == nil || through < 0 {
		return nil, false
	}
	tip, err := j.TipHeight()
	if err != nil || through > tip {
		return nil, false
	}
	for attempt := 0; attempt < 3; attempt++ {
		g := j.RewindGeneration()
		if g%2 == 1 {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		c.syncRewind(j, g)
		if w, ok := c.memo(j, through, g); ok {
			c.remember(through, tip, w, g)
			return w, true
		}
		w, err := c.computeThrough(j, through)
		if err != nil {
			return nil, false
		}
		if j.RewindGeneration() != g {
			continue
		}
		c.remember(through, tip, w, g)
		return new(big.Int).Set(w), true
	}
	return nil, false
}

// Ready reports whether marks reach the header tip (startup warm finished).
func (c *ChainWorkCache) Ready() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ready
}

func (c *ChainWorkCache) memo(j *store.HeaderJournal, through int64, g uint64) (*big.Int, bool) {
	c.mu.RLock()
	tip, recent := c.tip, c.recent
	c.mu.RUnlock()
	for _, m := range []chainWorkMemo{tip, recent} {
		if m.work != nil && m.rewind == g && m.height == through {
			return new(big.Int).Set(m.work), true
		}
	}
	// chainActive advances one block at a time: extend the last answer.
	for _, m := range []chainWorkMemo{recent, tip} {
		if m.work == nil || m.rewind != g || m.height != through-1 {
			continue
		}
		h80, err := j.ReadHeaderAt(through)
		if err != nil {
			return nil, false
		}
		return new(big.Int).Add(m.work, headerProof(h80)), true
	}
	return nil, false
}

func (c *ChainWorkCache) remember(through, tip int64, w *big.Int, g uint64) {
	m := chainWorkMemo{height: through, work: new(big.Int).Set(w), rewind: g}
	c.mu.Lock()
	if through == tip {
		c.tip = m
	} else {
		c.recent = m
	}
	c.mu.Unlock()
}

func (c *ChainWorkCache) computeThrough(j *store.HeaderJournal, through int64) (*big.Int, error) {
	need := (through + 1) / chainWorkMarkSpan
	if err := c.ensureMarks(j, need, -1); err != nil {
		return nil, err
	}
	sum := new(big.Int)
	from := int64(0)
	if need > 0 {
		c.mu.RLock()
		if int64(len(c.marks)) < need {
			c.mu.RUnlock()
			return nil, fmt.Errorf("chain work marks dropped during lookup")
		}
		sum.Set(c.marks[need-1].work)
		c.mu.RUnlock()
		from = need * chainWorkMarkSpan
	}
	var ps proofSummer
	err := j.ForEachHeader(from, through, func(_ int64, h80 []byte) error {
		ps.add(sum, h80)
		return nil
	})
	return sum, err
}

// ensureMarks extends marks until len(marks) >= need. limit < 0 extends all
// the way; otherwise at most limit marks per call (warm yields buildMu).
func (c *ChainWorkCache) ensureMarks(j *store.HeaderJournal, need int64, limit int) error {
	c.mu.RLock()
	have := int64(len(c.marks))
	c.mu.RUnlock()
	if have >= need {
		return nil
	}
	c.buildMu.Lock()
	defer c.buildMu.Unlock()
	c.loadLocked(j)
	for {
		g := j.RewindGeneration()
		c.validateLocked(j, g)
		c.mu.RLock()
		have = int64(len(c.marks))
		sum := new(big.Int)
		if have > 0 {
			sum.Set(c.marks[have-1].work)
		}
		c.mu.RUnlock()
		if have >= need {
			break
		}
		upto := need
		if limit > 0 && upto-have > int64(limit) {
			upto = have + int64(limit)
		}
		added := make([]chainWorkMark, 0, upto-have)
		var ps proofSummer
		err := j.ForEachHeader(have*chainWorkMarkSpan, upto*chainWorkMarkSpan-1, func(h int64, h80 []byte) error {
			ps.add(sum, h80)
			if (h+1)%chainWorkMarkSpan == 0 {
				added = append(added, chainWorkMark{hash: pow.BlockHashLE(h80), work: new(big.Int).Set(sum)})
			}
			return nil
		})
		if err != nil {
			return err
		}
		if j.RewindGeneration() != g {
			continue
		}
		c.mu.Lock()
		if int64(len(c.marks)) == have {
			c.marks = append(c.marks, added...)
		}
		n := len(c.marks)
		c.mu.Unlock()
		if n-c.saved >= chainWorkSaveEvery {
			c.saveLocked()
		}
		if limit > 0 {
			break
		}
	}
	return nil
}

func (c *ChainWorkCache) syncRewind(j *store.HeaderJournal, g uint64) {
	c.mu.RLock()
	ok := c.synced && c.rewind == g
	c.mu.RUnlock()
	if ok {
		return
	}
	c.buildMu.Lock()
	c.loadLocked(j)
	c.validateLocked(j, g)
	c.buildMu.Unlock()
}

// validateLocked keeps the longest prefix of marks whose block hash still
// matches the journal. A header at the same height with the same hash has the
// same ancestors, so validity is monotonic and a binary search finds the fork.
// Caller holds buildMu.
func (c *ChainWorkCache) validateLocked(j *store.HeaderJournal, g uint64) {
	c.mu.RLock()
	if c.synced && c.rewind == g {
		c.mu.RUnlock()
		return
	}
	marks := c.marks
	c.mu.RUnlock()
	matches := func(i int) bool {
		h80, err := j.ReadHeaderAt(int64(i+1)*chainWorkMarkSpan - 1)
		return err == nil && pow.BlockHashLE(h80) == marks[i].hash
	}
	keep := len(marks)
	if keep > 0 && !matches(keep-1) {
		lo, hi := 0, keep-1 // marks[hi] fails; find first failing index
		for lo < hi {
			mid := (lo + hi) / 2
			if matches(mid) {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		keep = lo
	}
	c.mu.Lock()
	if keep < len(c.marks) {
		c.marks = c.marks[:keep:keep]
	}
	changed := c.rewind != g
	c.rewind = g
	c.synced = true
	if changed {
		c.tip = chainWorkMemo{height: -1}
		c.recent = chainWorkMemo{height: -1}
	}
	n := len(c.marks)
	c.mu.Unlock()
	if n < c.saved {
		c.saved = -1
		c.saveLocked()
	}
}

func (c *ChainWorkCache) loadLocked(j *store.HeaderJournal) {
	if c.loaded {
		return
	}
	c.loaded = true
	if dir := j.ChainDir(); dir != "" {
		c.path = filepath.Join(dir, chainWorkMarksFile)
	}
	if c.path == "" {
		return
	}
	marks, err := readChainWorkMarks(c.path)
	if err != nil || len(marks) == 0 {
		return
	}
	c.mu.Lock()
	if len(c.marks) == 0 {
		c.marks = marks
		c.synced = false
	}
	c.saved = len(c.marks)
	c.mu.Unlock()
}

func (c *ChainWorkCache) saveLocked() {
	if c.path == "" {
		return
	}
	c.mu.RLock()
	marks := c.marks
	c.mu.RUnlock()
	if len(marks) == c.saved {
		return
	}
	if err := writeChainWorkMarks(c.path, marks); err == nil {
		c.saved = len(marks)
	}
}

// chainwork.marks: magic, span u32, count u32, count*(hash[32] work[32] BE),
// sha256 of everything before it.
func writeChainWorkMarks(path string, marks []chainWorkMark) error {
	var b bytes.Buffer
	b.Grow(16 + len(marks)*64 + 32)
	b.Write(chainWorkMarksMagic[:])
	var u [4]byte
	binary.LittleEndian.PutUint32(u[:], chainWorkMarkSpan)
	b.Write(u[:])
	binary.LittleEndian.PutUint32(u[:], uint32(len(marks)))
	b.Write(u[:])
	var w [32]byte
	for _, m := range marks {
		b.Write(m.hash[:])
		m.work.FillBytes(w[:])
		b.Write(w[:])
	}
	sum := sha256.Sum256(b.Bytes())
	b.Write(sum[:])
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readChainWorkMarks(path string) ([]chainWorkMark, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 16+32 || !bytes.Equal(data[:8], chainWorkMarksMagic[:]) {
		return nil, fmt.Errorf("chainwork marks: bad header")
	}
	body, tail := data[:len(data)-32], data[len(data)-32:]
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], tail) {
		return nil, fmt.Errorf("chainwork marks: checksum mismatch")
	}
	if binary.LittleEndian.Uint32(body[8:12]) != chainWorkMarkSpan {
		return nil, fmt.Errorf("chainwork marks: span changed")
	}
	n := int(binary.LittleEndian.Uint32(body[12:16]))
	if len(body) != 16+n*64 {
		return nil, fmt.Errorf("chainwork marks: size mismatch")
	}
	marks := make([]chainWorkMark, n)
	off := 16
	for i := range marks {
		copy(marks[i].hash[:], body[off:off+32])
		marks[i].work = new(big.Int).SetBytes(body[off+32 : off+64])
		off += 64
	}
	return marks, nil
}
