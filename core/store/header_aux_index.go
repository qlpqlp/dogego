// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	auxIndexMagic   = "DAIX"
	auxIndexVersion = uint32(1)
)

func auxIndexPath(auxPath string) string {
	return auxPath + ".idx"
}

// auxIndexLazyPersistEvery bounds how often appends rewrite headers_aux.bin.idx.
// The loader tail-scans from the indexed size, so an index that trails the
// journal by a few minutes of blocks costs microseconds at the next open.
const auxIndexLazyPersistEvery = 90 * time.Second

// FlushOffsetIndex persists the in-memory record offsets index to headers_aux.bin.idx.
func (a *HeaderAuxJournal) FlushOffsetIndex() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.persistOffsetIndexLocked()
}

// persistOffsetIndexLocked writes the index synchronously. Caller holds a.mu
// for writing. Use for truncate/rebuild/shutdown; appends go through
// scheduleOffsetIndexPersistLocked.
func (a *HeaderAuxJournal) persistOffsetIndexLocked() {
	if a == nil || a.path == "" {
		return
	}
	st, err := os.Stat(a.path)
	if err != nil {
		return
	}
	if writeOffsetIndexFile(a.path, a.offsets, st.Size()) {
		a.idxDirty = false
		a.idxLastSave = time.Now()
		// Drop any in-flight background snapshot: it is older than what was just written.
		a.idxGen++
	}
}

// scheduleOffsetIndexPersistLocked marks the index dirty and, at most every
// auxIndexLazyPersistEvery, writes a snapshot of the offsets in the background.
// Caller holds a.mu for writing. The 50 MB index used to be rewritten and
// fsynced under a.mu on every appended header; every peer read loop serving
// getheaders (recordByteRange) and every header append waited behind it, which
// is how a node with 33 peers sat 10+ minutes behind the tip (live: 6403663
// while the network was at 6403671, 31 goroutines parked in recordByteRange).
func (a *HeaderAuxJournal) scheduleOffsetIndexPersistLocked() {
	if a == nil || a.path == "" {
		return
	}
	a.idxDirty = true
	if !a.idxLastSave.IsZero() && time.Since(a.idxLastSave) < auxIndexLazyPersistEvery {
		return
	}
	if !a.idxSaving.CompareAndSwap(false, true) {
		return
	}
	st, err := os.Stat(a.path)
	if err != nil {
		a.idxSaving.Store(false)
		return
	}
	offs := make([]int64, len(a.offsets))
	copy(offs, a.offsets)
	size := st.Size()
	gen := a.idxGen
	a.idxDirty = false
	a.idxLastSave = time.Now()
	go func() {
		defer a.idxSaving.Store(false)
		a.writeOffsetIndexSnapshot(offs, size, gen)
	}()
}

// writeOffsetIndexSnapshot writes offs to a temp file without holding a.mu, then
// publishes it only if no patch/truncate changed existing offsets meanwhile.
func (a *HeaderAuxJournal) writeOffsetIndexSnapshot(offs []int64, size int64, gen uint64) {
	path := auxIndexPath(a.path)
	tmp := path + ".lazy.tmp"
	if !writeOffsetIndexTo(tmp, offs, size) {
		_ = os.Remove(tmp)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.idxGen != gen {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
		}
	}
}

// writeOffsetIndexFile atomically replaces auxPath+".idx" with offs/size.
func writeOffsetIndexFile(auxPath string, offs []int64, size int64) bool {
	path := auxIndexPath(auxPath)
	tmp := path + ".tmp"
	if !writeOffsetIndexTo(tmp, offs, size) {
		_ = os.Remove(tmp)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return false
		}
	}
	return true
}

// writeOffsetIndexTo writes the index header and offsets to tmp and fsyncs it.
func writeOffsetIndexTo(tmp string, offs []int64, size int64) bool {
	f, err := os.Create(tmp)
	if err != nil {
		return false
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
		}
	}()
	w := bufio.NewWriterSize(f, 4<<20)
	var hdr [24]byte
	copy(hdr[0:4], auxIndexMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], auxIndexVersion)
	binary.LittleEndian.PutUint64(hdr[8:16], uint64(size))
	binary.LittleEndian.PutUint64(hdr[16:24], uint64(len(offs)))
	if _, err := w.Write(hdr[:]); err != nil {
		return false
	}
	const chunkCount = 8192
	var chunkBuf [chunkCount * 8]byte
	for len(offs) > 0 {
		m := len(offs)
		if m > chunkCount {
			m = chunkCount
		}
		for i := 0; i < m; i++ {
			binary.LittleEndian.PutUint64(chunkBuf[i*8:(i+1)*8], uint64(offs[i]))
		}
		if _, err := w.Write(chunkBuf[:m*8]); err != nil {
			return false
		}
		offs = offs[m:]
	}
	if err := w.Flush(); err != nil {
		return false
	}
	if err := f.Sync(); err != nil {
		return false
	}
	if err := f.Close(); err != nil {
		return false
	}
	ok = true
	return true
}

func (a *HeaderAuxJournal) tryLoadOffsetIndex(auxSize int64) bool {
	path := auxIndexPath(a.path)
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [24]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil || string(hdr[0:4]) != auxIndexMagic {
		return false
	}
	ver := binary.LittleEndian.Uint32(hdr[4:8])
	if ver != auxIndexVersion {
		return false
	}
	indexedSize := int64(binary.LittleEndian.Uint64(hdr[8:16]))
	n := binary.LittleEndian.Uint64(hdr[16:24])
	if n > 20_000_000 {
		return false
	}
	st, err := f.Stat()
	if err != nil || st.Size() != int64(24+n*8) {
		return false
	}
	offs := make([]int64, n)
	const chunkCount = 8192
	var chunkBuf [chunkCount * 8]byte
	readOffs := offs
	for len(readOffs) > 0 {
		m := len(readOffs)
		if m > chunkCount {
			m = chunkCount
		}
		if _, err := io.ReadFull(f, chunkBuf[:m*8]); err != nil {
			return false
		}
		for i := 0; i < m; i++ {
			readOffs[i] = int64(binary.LittleEndian.Uint64(chunkBuf[i*8 : (i+1)*8]))
		}
		readOffs = readOffs[m:]
	}

	if indexedSize == auxSize {
		a.offsets = offs
		return true
	}

	// Chain grew (new blocks appended since index was saved):
	// Do incremental catchup from indexedSize to auxSize without rescanning all records.
	if indexedSize > 0 && indexedSize < auxSize && len(offs) > 0 {
		tailOffs, err := a.scanTailOffsets(indexedSize, auxSize)
		if err == nil {
			a.offsets = append(offs, tailOffs...)
			a.persistOffsetIndexLocked()
			return true
		}
	}

	// Chain was truncated/reorged (auxSize < indexedSize):
	// Truncate in memory if auxSize matches a known boundary.
	if indexedSize > auxSize && auxSize > 0 && len(offs) > 0 {
		idx := sort.Search(len(offs), func(i int) bool {
			return offs[i] >= auxSize
		})
		if idx < len(offs) && offs[idx] == auxSize {
			a.offsets = offs[:idx]
			a.persistOffsetIndexLocked()
			return true
		}
	}

	return false
}

func (a *HeaderAuxJournal) scanTailOffsets(fromPos, toPos int64) ([]int64, error) {
	f, err := os.Open(a.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var tail []int64
	end, err := scanAuxRecords(f, fromPos, toPos, func(pos, recordLen int64) bool {
		tail = append(tail, pos)
		return true
	})
	if err != nil {
		return nil, err
	}
	if end != toPos {
		return nil, fmt.Errorf("header aux tail mismatch: scanned %d, want %d", end, toPos)
	}
	return tail, nil
}

func (a *HeaderAuxJournal) rebuildOffsetsStream(auxSize int64) error {
	f, err := os.Open(a.path)
	if err != nil {
		return err
	}
	defer f.Close()

	capEstimate := int(auxSize / 600)
	if capEstimate < 1<<20 {
		capEstimate = 1 << 20
	}
	offs := make([]int64, 0, capEstimate)

	lastReport := int64(-1)
	base := filepath.Base(a.path)

	end, err := scanAuxRecords(f, 0, auxSize, func(pos, recordLen int64) bool {
		offs = append(offs, pos)
		if pos-lastReport >= 64<<20 || pos+recordLen == auxSize {
			SetBootStatus(BootStatus{
				Stage:      "headers_aux",
				File:       base,
				BytesDone:  pos + recordLen,
				BytesTotal: auxSize,
				ItemsDone:  uint64(len(offs)),
				Detail:     "Indexing merge-mined header aux records",
			})
			lastReport = pos
		}
		return true
	})
	if err != nil {
		return fmt.Errorf("header aux rebuild scan at %d: %w", end, err)
	}
	if end < auxSize {
		return fmt.Errorf("header aux truncated at %d (expected %d)", end, auxSize)
	}

	a.offsets = offs
	a.persistOffsetIndexLocked()
	return nil
}

// scanAuxRecords scans length-prefixed aux records in [fromPos, toPos) within f.
// It uses an 8 MiB sliding chunk buffer to achieve maximum sequential I/O throughput
// and eliminates per-record heap allocations.
func scanAuxRecords(f *os.File, fromPos, toPos int64, onRecord func(startPos, recordLen int64) bool) (int64, error) {
	if fromPos < 0 {
		fromPos = 0
	}
	if toPos <= fromPos {
		return fromPos, nil
	}
	if _, err := f.Seek(fromPos, io.SeekStart); err != nil {
		return fromPos, err
	}

	const bufSize = 8 << 20
	buf := make([]byte, bufSize)
	var (
		bufLen = 0
		cursor = 0
		curPos = fromPos
	)

	for curPos < toPos {
		avail := bufLen - cursor
		needed := 9
		if int64(needed) > toPos-curPos {
			needed = int(toPos - curPos)
		}
		if avail < needed {
			if avail > 0 {
				copy(buf[0:avail], buf[cursor:bufLen])
			}
			cursor = 0
			bufLen = avail

			toRead := len(buf) - bufLen
			if int64(toRead) > toPos-(curPos+int64(avail)) {
				toRead = int(toPos - (curPos + int64(avail)))
			}
			if toRead > 0 {
				nr, rerr := f.Read(buf[bufLen : bufLen+toRead])
				bufLen += nr
				avail = bufLen - cursor
				if rerr != nil && rerr != io.EOF {
					return curPos, rerr
				}
				if nr == 0 {
					break
				}
			}
			if avail < 1 {
				break
			}
		}

		// Fast path for runs of empty records (0x00)
		for cursor < bufLen && buf[cursor] == 0 && curPos < toPos {
			if !onRecord(curPos, 1) {
				return curPos + 1, nil
			}
			curPos++
			cursor++
		}
		if curPos >= toPos || cursor >= bufLen {
			continue
		}

		b := buf[cursor]
		var prefix int
		var n uint64
		switch b {
		case 253:
			if bufLen-cursor < 3 {
				return curPos, nil
			}
			prefix = 3
			n = uint64(binary.LittleEndian.Uint16(buf[cursor+1 : cursor+3]))
		case 254:
			if bufLen-cursor < 5 {
				return curPos, nil
			}
			prefix = 5
			n = uint64(binary.LittleEndian.Uint32(buf[cursor+1 : cursor+5]))
		case 255:
			if bufLen-cursor < 9 {
				return curPos, nil
			}
			prefix = 9
			n = binary.LittleEndian.Uint64(buf[cursor+1 : cursor+9])
		default:
			prefix = 1
			n = uint64(b)
		}

		if n > 32<<20 {
			// AuxPoW record cannot realistically exceed 32MB; guard against corruption/wraparound.
			break
		}
		recordLen := int64(prefix) + int64(n)
		if recordLen <= 0 || curPos+recordLen > toPos || curPos+recordLen < curPos {
			break
		}

		if !onRecord(curPos, recordLen) {
			return curPos + recordLen, nil
		}

		curPos += recordLen
		newCursor := cursor + int(recordLen)
		if newCursor <= bufLen {
			cursor = newCursor
		} else {
			if _, err := f.Seek(curPos, io.SeekStart); err != nil {
				return curPos - recordLen, err
			}
			cursor = 0
			bufLen = 0
		}
	}

	return curPos, nil
}

func readCompactSizeCounting(r *bufio.Reader) (n uint64, prefix int, err error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, 0, err
	}
	switch b {
	case 253:
		var buf [2]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return 0, 0, err
		}
		return uint64(binary.LittleEndian.Uint16(buf[:])), 3, nil
	case 254:
		var buf [4]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return 0, 0, err
		}
		return uint64(binary.LittleEndian.Uint32(buf[:])), 5, nil
	case 255:
		var buf [8]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return 0, 0, err
		}
		return binary.LittleEndian.Uint64(buf[:]), 9, nil
	default:
		return uint64(b), 1, nil
	}
}
