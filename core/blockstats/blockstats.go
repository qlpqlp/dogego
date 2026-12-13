// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

// Package blockstats keeps a compact per-block statistics ring for the most
// recent ~90 days of the chain (tx count, size, fees, output volume, pool,
// transfer-size bands) so the dashboard can draw explorer-style daily and
// hourly charts without rescanning raw bodies on every request.
//
// Every record is derived from a real stored block payload read through the
// RawBlockStore and cross-checked against the header journal hash. Heights
// whose body is not stored yet are simply absent until it arrives.
package blockstats

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dogego/chain"
	"dogego/consensus"
	"dogego/pools"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

const (
	// Capacity is how many most-recent heights the ring remembers (~91 days at 1 block/min).
	Capacity = 1 << 17
	recSize  = 64
	hdrSize  = 64
	magic    = "DGBS"
	version  = 1
	// Bands is the number of transfer-size buckets per block (see BandEdges).
	Bands = 8

	flagValid  = 1 << 0
	flagAuxPoW = 1 << 1
)

// BandEdges are the lower bounds (DOGE) of the transfer-size buckets. A
// non-coinbase transaction is bucketed by its total output value.
var BandEdges = [Bands]float64{0, 1, 10, 100, 1_000, 10_000, 100_000, 1_000_000}

// BandLabels are display labels matching BandEdges.
var BandLabels = [Bands]string{"< 1", "1 - 10", "10 - 100", "100 - 1K", "1K - 10K", "10K - 100K", "100K - 1M", "≥ 1M"}

// Record is one block's statistics.
type Record struct {
	Height     uint32
	Time       uint32
	Bits       uint32
	NTx        uint32
	Size       uint32
	Fees       int64 // koinu: coinbase outputs − subsidy (clamped ≥ 0)
	OutValue   int64 // koinu: total non-coinbase output value
	Pool       uint16
	Flags      uint8
	Bands      [Bands]uint16
	HashPrefix uint32 // first 4 LE bytes of the block hash (reorg check)
}

func (r *Record) valid() bool { return r.Flags&flagValid != 0 }

func (r *Record) encode(b []byte) {
	binary.LittleEndian.PutUint32(b[0:], r.Height)
	binary.LittleEndian.PutUint32(b[4:], r.Time)
	binary.LittleEndian.PutUint32(b[8:], r.Bits)
	binary.LittleEndian.PutUint32(b[12:], r.NTx)
	binary.LittleEndian.PutUint32(b[16:], r.Size)
	binary.LittleEndian.PutUint64(b[20:], uint64(r.Fees))
	binary.LittleEndian.PutUint64(b[28:], uint64(r.OutValue))
	binary.LittleEndian.PutUint16(b[36:], r.Pool)
	b[38] = r.Flags
	b[39] = 0
	for i := 0; i < Bands; i++ {
		binary.LittleEndian.PutUint16(b[40+2*i:], r.Bands[i])
	}
	binary.LittleEndian.PutUint32(b[56:], r.HashPrefix)
	binary.LittleEndian.PutUint32(b[60:], 0)
}

func (r *Record) decode(b []byte) {
	r.Height = binary.LittleEndian.Uint32(b[0:])
	r.Time = binary.LittleEndian.Uint32(b[4:])
	r.Bits = binary.LittleEndian.Uint32(b[8:])
	r.NTx = binary.LittleEndian.Uint32(b[12:])
	r.Size = binary.LittleEndian.Uint32(b[16:])
	r.Fees = int64(binary.LittleEndian.Uint64(b[20:]))
	r.OutValue = int64(binary.LittleEndian.Uint64(b[28:]))
	r.Pool = binary.LittleEndian.Uint16(b[36:])
	r.Flags = b[38]
	for i := 0; i < Bands; i++ {
		r.Bands[i] = binary.LittleEndian.Uint16(b[40+2*i:])
	}
	r.HashPrefix = binary.LittleEndian.Uint32(b[56:])
}

// Indexer owns the ring file and fills it from stored block bodies.
type Indexer struct {
	mu      sync.RWMutex
	recs    []Record
	file    *os.File
	names   []string // pool id → label ("" at index 0 = unidentified)
	nameIdx map[string]uint16
	namesFn string

	j         *store.HeaderJournal
	raw       *store.RawBlockStore
	net       chain.Network
	pubVer    byte
	scriptVer byte

	// indexedTip is the highest height whose record is current with the journal.
	indexedTip int64
	// backfillCursor is the next height to try when filling older heights.
	backfillCursor int64
	lastScanAt     time.Time
	scanned        int64
}

// Open loads (or creates) blockstats.bin under dir.
func Open(dir string, j *store.HeaderJournal, raw *store.RawBlockStore, p chain.Params) (*Indexer, error) {
	if j == nil || raw == nil {
		return nil, errors.New("blockstats: header journal and raw store required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	fn := filepath.Join(dir, "blockstats.bin")
	f, err := os.OpenFile(fn, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	x := &Indexer{
		recs:           make([]Record, Capacity),
		file:           f,
		names:          []string{""},
		nameIdx:        map[string]uint16{"": 0},
		namesFn:        filepath.Join(dir, "blockstats.names"),
		j:              j,
		raw:            raw,
		net:            p.Net,
		pubVer:         p.PubkeyHashAddrID,
		scriptVer:      p.ScriptHashAddrID,
		indexedTip:     -1,
		backfillCursor: -1,
	}
	if err := x.load(); err != nil {
		// Corrupt or old layout: start over (statistics only, re-derived from bodies).
		_ = f.Truncate(0)
		if werr := x.writeHeader(); werr != nil {
			_ = f.Close()
			return nil, werr
		}
	}
	x.loadNames()
	return x, nil
}

// Close flushes and closes the ring file.
func (x *Indexer) Close() error {
	if x == nil || x.file == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	err := x.file.Close()
	x.file = nil
	return err
}

func (x *Indexer) writeHeader() error {
	var h [hdrSize]byte
	copy(h[0:4], magic)
	binary.LittleEndian.PutUint32(h[4:], version)
	binary.LittleEndian.PutUint32(h[8:], Capacity)
	binary.LittleEndian.PutUint32(h[12:], recSize)
	_, err := x.file.WriteAt(h[:], 0)
	return err
}

func (x *Indexer) load() error {
	st, err := x.file.Stat()
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		return x.writeHeader()
	}
	var h [hdrSize]byte
	if _, err := x.file.ReadAt(h[:], 0); err != nil {
		return err
	}
	if string(h[0:4]) != magic || binary.LittleEndian.Uint32(h[4:]) != version ||
		binary.LittleEndian.Uint32(h[8:]) != Capacity || binary.LittleEndian.Uint32(h[12:]) != recSize {
		return errors.New("blockstats: layout mismatch")
	}
	want := int64(hdrSize + Capacity*recSize)
	if st.Size() < want {
		// Partially written ring: read what exists; the rest stays empty.
		want = st.Size()
	}
	buf := make([]byte, want-hdrSize)
	if _, err := x.file.ReadAt(buf, hdrSize); err != nil && !errors.Is(err, os.ErrClosed) {
		if len(buf) == 0 {
			return nil
		}
	}
	n := len(buf) / recSize
	maxH := int64(-1)
	for i := 0; i < n; i++ {
		var r Record
		r.decode(buf[i*recSize:])
		if !r.valid() || int(r.Height%Capacity) != i {
			continue
		}
		x.recs[i] = r
		if int64(r.Height) > maxH {
			maxH = int64(r.Height)
		}
	}
	x.indexedTip = maxH
	return nil
}

func (x *Indexer) loadNames() {
	b, err := os.ReadFile(x.namesFn)
	if err != nil {
		return
	}
	start := 0
	for i := 0; i <= len(b); i++ {
		if i == len(b) || b[i] == '\n' {
			line := string(b[start:i])
			start = i + 1
			if line == "" {
				continue
			}
			if _, ok := x.nameIdx[line]; ok {
				continue
			}
			x.nameIdx[line] = uint16(len(x.names))
			x.names = append(x.names, line)
		}
	}
}

func (x *Indexer) poolID(name string) uint16 {
	if name == "" {
		return 0
	}
	if id, ok := x.nameIdx[name]; ok {
		return id
	}
	if len(x.names) >= 1<<16-1 {
		return 0
	}
	id := uint16(len(x.names))
	x.names = append(x.names, name)
	x.nameIdx[name] = id
	if f, err := os.OpenFile(x.namesFn, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(name + "\n")
		_ = f.Close()
	}
	return id
}

// PoolName resolves a pool id to its label ("" when unidentified).
func (x *Indexer) PoolName(id uint16) string {
	if int(id) < len(x.names) {
		return x.names[id]
	}
	return ""
}

func (x *Indexer) putLocked(r Record) {
	i := int(r.Height % Capacity)
	x.recs[i] = r
	if x.file != nil {
		var b [recSize]byte
		r.encode(b[:])
		_, _ = x.file.WriteAt(b[:], int64(hdrSize+i*recSize))
	}
}

// Get returns the record at height when present and current.
func (x *Indexer) Get(h int64) (Record, bool) {
	if x == nil || h < 0 {
		return Record{}, false
	}
	x.mu.RLock()
	r := x.recs[int(h%Capacity)]
	x.mu.RUnlock()
	if !r.valid() || int64(r.Height) != h {
		return Record{}, false
	}
	return r, true
}

// errBodyMissing is returned by build when the body is not stored yet.
var errBodyMissing = errors.New("body not stored")

// build derives one record from the header journal and stored body.
func (x *Indexer) build(h int64) (Record, error) {
	hash, err := x.j.HashAt(h)
	if err != nil {
		return Record{}, err
	}
	h80, err := x.j.ReadHeaderAt(h)
	if err != nil || len(h80) < 80 {
		return Record{}, fmt.Errorf("header %d: %v", h, err)
	}
	if !x.raw.HasStoredBody(hash, store.MinRawBlockBytes(x.net, h)) {
		return Record{}, errBodyMissing
	}
	payload, err := x.raw.Get(hash)
	if err != nil {
		return Record{}, err
	}
	if got := pow.BlockHashLE(payload[:80]); got != hash {
		return Record{}, fmt.Errorf("stored body hash mismatch at %d", h)
	}
	var prev [32]byte
	copy(prev[:], h80[4:36])
	rec := Record{
		Height:     uint32(h),
		Time:       binary.LittleEndian.Uint32(h80[68:72]),
		Bits:       binary.LittleEndian.Uint32(h80[72:76]),
		Size:       uint32(len(payload)),
		Flags:      flagValid,
		HashPrefix: binary.LittleEndian.Uint32(hash[0:4]),
	}
	var coinbaseOut int64
	err = wire.ForEachBlockTx(payload, func(idx uint32, tx *wire.Tx) error {
		rec.NTx++
		var total int64
		for _, o := range tx.Vout {
			total += o.Value
		}
		if idx == 0 {
			coinbaseOut = total
			return nil
		}
		rec.OutValue += total
		b := bandFor(total)
		if rec.Bands[b] < 0xffff {
			rec.Bands[b]++
		}
		return nil
	})
	if err != nil {
		return Record{}, err
	}
	subsidy := consensus.BlockSubsidy(h, prev, x.net)
	if fees := coinbaseOut - subsidy; fees > 0 {
		rec.Fees = fees
	}
	attr := pools.IdentifyPayload(payload, x.pubVer, x.scriptVer)
	if attr.AuxPoW {
		rec.Flags |= flagAuxPoW
	}
	label := attr.Name
	if label == "" && attr.Address != "" {
		// Keep unidentified blocks grouped by payout address so repeated
		// unknown miners still show as one slice (labelled by address).
		label = "addr:" + attr.Address
	}
	rec.Pool = x.poolID(label)
	return rec, nil
}

func bandFor(koinu int64) int {
	doge := float64(koinu) / consensus.KoinuPerCoin
	b := 0
	for i := 1; i < Bands; i++ {
		if doge >= BandEdges[i] {
			b = i
		}
	}
	return b
}

// Run keeps the ring current. busy reports when the node is under IBD or
// connect pressure so the indexer only trickles; it returns when ctx ends.
func (x *Indexer) Run(ctx interface{ Done() <-chan struct{} }, busy func() bool) {
	if x == nil {
		return
	}
	for {
		n := x.Step(busy)
		var wait time.Duration
		switch {
		case n > 0 && (busy == nil || !busy()):
			wait = 10 * time.Millisecond
		case n > 0:
			wait = 250 * time.Millisecond
		default:
			wait = 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Step processes one batch: refreshes the tip (handles reorgs), fills new
// heights forward, then backfills older heights inside the window. It returns
// how many records were written.
func (x *Indexer) Step(busy func() bool) int {
	if x == nil {
		return 0
	}
	tip, err := x.j.TipHeight()
	if err != nil || tip < 0 {
		return 0
	}
	batch := 256
	if busy != nil && busy() {
		batch = 16
	}
	written := 0
	// Reorg check: the top few heights must match the journal hash.
	x.mu.Lock()
	for h := tip; h >= 0 && h > tip-8; h-- {
		r := x.recs[int(h%Capacity)]
		if !r.valid() || int64(r.Height) != h {
			continue
		}
		hash, err := x.j.HashAt(h)
		if err != nil {
			break
		}
		if binary.LittleEndian.Uint32(hash[0:4]) != r.HashPrefix {
			x.recs[int(h%Capacity)] = Record{}
			if x.indexedTip >= h {
				x.indexedTip = h - 1
			}
		}
	}
	lo := tip - Capacity + 1
	if lo < 0 {
		lo = 0
	}
	start := x.indexedTip + 1
	if start < lo {
		start = lo
	}
	x.mu.Unlock()

	// Forward fill from the last indexed tip toward the journal tip.
	for h := start; h <= tip && written < batch; h++ {
		rec, err := x.build(h)
		if err != nil {
			if errors.Is(err, errBodyMissing) {
				// Bodies behind headers: stop here; backfill handles older gaps.
				break
			}
			continue
		}
		x.mu.Lock()
		x.putLocked(rec)
		if h > x.indexedTip {
			x.indexedTip = h
		}
		x.mu.Unlock()
		written++
	}
	if written >= batch {
		return written
	}
	// Backfill: walk down from the tip looking for empty slots in the window.
	x.mu.Lock()
	cur := x.backfillCursor
	if cur < lo || cur > tip {
		cur = tip
	}
	x.mu.Unlock()
	checked := 0
	h := cur
	for ; h >= lo && written < batch && checked < 4096; h-- {
		checked++
		x.mu.RLock()
		r := x.recs[int(h%Capacity)]
		x.mu.RUnlock()
		if r.valid() && int64(r.Height) == h {
			continue
		}
		rec, err := x.build(h)
		if err != nil {
			continue
		}
		x.mu.Lock()
		x.putLocked(rec)
		x.mu.Unlock()
		written++
	}
	// h is now one below the last examined height; wrap to the tip once the
	// window has been walked so newly stored bodies get picked up next pass.
	if h < lo {
		h = tip
	}
	x.mu.Lock()
	x.backfillCursor = h
	x.lastScanAt = time.Now()
	x.scanned += int64(written)
	x.mu.Unlock()
	return written
}

// Coverage reports how many heights in the window have records.
func (x *Indexer) Coverage() (have, window int64, tip int64) {
	if x == nil {
		return 0, 0, -1
	}
	tip, err := x.j.TipHeight()
	if err != nil || tip < 0 {
		return 0, 0, -1
	}
	lo := tip - Capacity + 1
	if lo < 0 {
		lo = 0
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	for h := lo; h <= tip; h++ {
		r := x.recs[int(h%Capacity)]
		if r.valid() && int64(r.Height) == h {
			have++
		}
	}
	return have, tip - lo + 1, tip
}
