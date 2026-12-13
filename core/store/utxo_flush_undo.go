// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"dogego/applog"

	"github.com/cockroachdb/pebble"
)

// Flush undo is the missing half of Core's interrupted-flush recovery.
//
// A multi-batch chainstate flush can commit coin deletes before the new tip.
// Replaying blocks on top of those deletes cannot recreate coins that were
// spent in the flushed window and created before it, so the tip walks backward
// and connect stays stuck. Core writes undo data first, and on restart rolls
// the UTXO set back to the last consistent height, then reconnects only that
// window (minutes, not a chain scan).
//
// The undo file is written and fsynced before any coin batch. It is applied
// only when the pending-flush marker is also present. A crash before the
// marker leaves the previous flush intact; startup deletes the orphan file.

const flushUndoMagic = "DGU1"

type flushUndoEntry struct {
	key [36]byte
	// val nil: this flush created the coin (rollback deletes it).
	// val set: previous on-disk coin (rollback restores it).
	val []byte
}

func flushUndoPath(dir string) string {
	return filepath.Join(dir, "flush-undo")
}

// HasFlushUndo reports whether a crash-recovery undo file is present.
func (u *UtxoCache) HasFlushUndo() bool {
	if u == nil || u.db == nil {
		return false
	}
	_, err := os.Stat(flushUndoPath(u.db.dir))
	return err == nil
}

// writeFlushUndoLocked snapshots every dirty coin's pre-flush disk image.
// Caller holds u.mu. Must run before any coin batch from this flush.
func (u *UtxoCache) writeFlushUndoLocked(from, to int64) error {
	if u == nil || u.db == nil {
		return nil
	}
	var entries []flushUndoEntry
	var lookup [][36]byte
	for k, c := range u.coins {
		if !c.dirty() {
			continue
		}
		// FRESH coins are known absent from disk: rollback deletes them, and a
		// point read per created output was millions of random Pebble gets
		// under u.mu before every large flush.
		if c.fresh() {
			if !c.spent() {
				entries = append(entries, flushUndoEntry{key: k})
			}
			continue
		}
		if c.flags&utxoCoinFlagDiskImage != 0 {
			val := encodeUtxoCoinValue(nil, c.value, c.height, c.coinbase(), c.pk[:c.pkLen])
			entries = append(entries, flushUndoEntry{key: k, val: val})
			continue
		}
		lookup = append(lookup, k)
	}
	sort.Slice(lookup, func(i, j int) bool { return bytes.Compare(lookup[i][:], lookup[j][:]) < 0 })
	for _, k := range lookup {
		prev, found, err := u.db.get(k)
		if err != nil {
			return err
		}
		if found {
			val := encodeUtxoCoinValue(nil, prev.Value, int32(prev.Height), prev.Coinbase, prev.PkScript)
			entries = append(entries, flushUndoEntry{key: k, val: val})
			continue
		}
		if c := u.coins[k]; !c.spent() {
			entries = append(entries, flushUndoEntry{key: k})
		}
	}
	return writeFlushUndoFile(u.db.dir, from, to, entries)
}

func writeFlushUndoFile(dir string, from, to int64, entries []flushUndoEntry) error {
	tmp := flushUndoPath(dir) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// Streamed: a multi-million-coin undo assembled in one slice pushed the
	// process past the RAM governor's hard ceiling right after each flush.
	w := bufio.NewWriterSize(f, 1<<20)
	var hdr [24]byte
	binary.LittleEndian.PutUint64(hdr[0:8], uint64(from))
	binary.LittleEndian.PutUint64(hdr[8:16], uint64(to))
	binary.LittleEndian.PutUint64(hdr[16:24], uint64(len(entries)))
	_, _ = w.WriteString(flushUndoMagic)
	_, _ = w.Write(hdr[:])
	for i := range entries {
		_, _ = w.Write(entries[i].key[:])
		var ln [4]byte
		binary.LittleEndian.PutUint32(ln[:], uint32(len(entries[i].val)))
		_, _ = w.Write(ln[:])
		_, _ = w.Write(entries[i].val)
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	dst := flushUndoPath(dir)
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}

// flushUndoIndex is the undo file held once in memory with one offset per
// record. A slice of flushUndoEntry cost 64 bytes plus a value copy per coin:
// a 110M-coin undo (4.5 GB file) needed ~12 GB and minutes of allocation
// before the first restore log line.
type flushUndoIndex struct {
	buf  []byte
	offs []uint64
}

func (x *flushUndoIndex) key(i int) []byte {
	o := x.offs[i]
	return x.buf[o : o+36]
}

func (x *flushUndoIndex) val(i int) []byte {
	o := x.offs[i] + 36
	ln := uint64(binary.LittleEndian.Uint32(x.buf[o : o+4]))
	return x.buf[o+4 : o+4+ln]
}

func readFlushUndoFile(dir string) (from, to int64, idx *flushUndoIndex, err error) {
	path := flushUndoPath(dir)
	if st, serr := os.Stat(path); serr == nil {
		applog.Line("utxo", fmt.Sprintf("chainstate undo: reading %d MiB undo file", st.Size()>>20))
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, nil, err
	}
	if len(b) < len(flushUndoMagic)+24 || string(b[:len(flushUndoMagic)]) != flushUndoMagic {
		return 0, 0, nil, fmt.Errorf("chainstate undo: bad header")
	}
	p := uint64(len(flushUndoMagic))
	from = int64(binary.LittleEndian.Uint64(b[p : p+8]))
	to = int64(binary.LittleEndian.Uint64(b[p+8 : p+16]))
	n := binary.LittleEndian.Uint64(b[p+16 : p+24])
	p += 24
	size := uint64(len(b))
	if n > size/40 {
		return 0, 0, nil, fmt.Errorf("chainstate undo: truncated")
	}
	idx = &flushUndoIndex{buf: b, offs: make([]uint64, 0, n)}
	for i := uint64(0); i < n; i++ {
		if size-p < 36+4 {
			return 0, 0, nil, fmt.Errorf("chainstate undo: truncated")
		}
		ln := uint64(binary.LittleEndian.Uint32(b[p+36 : p+40]))
		if size-p-40 < ln {
			return 0, 0, nil, fmt.Errorf("chainstate undo: truncated value")
		}
		idx.offs = append(idx.offs, p)
		p += 40 + ln
	}
	return from, to, idx, nil
}

func removeFlushUndo(dir string) {
	_ = os.Remove(flushUndoPath(dir))
	_ = os.Remove(flushUndoPath(dir) + ".tmp")
}

// RollbackFlushUndo restores the chainstate to the pre-flush height using the
// undo file, then clears the pending marker. Caller must not already hold u.mu.
func (u *UtxoCache) RollbackFlushUndo() error {
	if u == nil || u.db == nil {
		return fmt.Errorf("chainstate undo: no database")
	}
	u.lock()
	defer u.unlock()
	from, _, idx, err := readFlushUndoFile(u.db.dir)
	if err != nil {
		return err
	}
	total := len(idx.offs)
	applog.Line("utxo", fmt.Sprintf("chainstate undo: sorting %d coin(s) by key", total))
	// Key order turns millions of random point reads (an hour on a mini PC
	// disk, with no log line) into one forward iterator pass.
	sort.Slice(idx.offs, func(i, j int) bool { return bytes.Compare(idx.key(i), idx.key(j)) < 0 })
	it, err := u.db.db.NewIter(&pebble.IterOptions{LowerBound: utxoCoinLower, UpperBound: utxoCoinUpper})
	if err != nil {
		return err
	}
	defer it.Close()
	applog.Line("utxo", fmt.Sprintf("chainstate undo: restoring %d coin(s) to height %d", total, from))
	b := u.db.db.NewBatch()
	defer func() { b.Close() }()
	var countDelta int64
	var key [36]byte
	for i := 0; i < total; i++ {
		copy(key[:], idx.key(i))
		val := idx.val(i)
		kb := utxoCoinKey(key)
		found := it.SeekGE(kb) && bytes.Equal(it.Key(), kb)
		if ierr := it.Error(); ierr != nil {
			return ierr
		}
		if i > 0 && i%1_000_000 == 0 {
			applog.Line("utxo", fmt.Sprintf("chainstate undo: %d/%d coin(s) restored", i, total))
		}
		if len(val) > 0 {
			if err := b.Set(kb, val, nil); err != nil {
				return err
			}
			if !found {
				countDelta++
			}
		} else if found {
			if err := b.Delete(kb, nil); err != nil {
				return err
			}
			countDelta--
		}
		if b.Len() >= utxoDBBatchBytes {
			if err := b.Commit(pebble.NoSync); err != nil {
				return err
			}
			b.Close()
			b = u.db.db.NewBatch()
		}
	}
	nextCount := u.count + countDelta
	if nextCount < 0 {
		nextCount = 0
	}
	if err := b.Set(utxoMetaTip, []byte(strconv.FormatInt(from, 10)), nil); err != nil {
		return err
	}
	if err := b.Set(utxoMetaCount, []byte(strconv.FormatInt(nextCount, 10)), nil); err != nil {
		return err
	}
	if err := b.Delete(utxoMetaPending, nil); err != nil {
		return err
	}
	if err := b.Commit(pebble.Sync); err != nil {
		return err
	}
	u.db.tip = from
	u.db.count = nextCount
	u.db.pendingFrom, u.db.pendingTo = -1, -1
	u.tipHeight = from
	u.count = nextCount
	u.coins = make(map[[36]byte]utxoCoin)
	u.longPk = nil
	u.publishLocked()
	u.db.writeTipSidecar()
	removeFlushUndo(u.db.dir)
	return nil
}
