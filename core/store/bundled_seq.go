// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// ContiguousSeq walks bundled blk*.dat records in append order (height 0, 1, 2, …).
// Wallet history catch-up uses this instead of per-hash locator Get, which on NTFS
// opens a locator file for every height when locators.jnl does not cover the whole chain.
type ContiguousSeq struct {
	dir     string
	files   []uint32
	fileIdx int
	f       *os.File
	off     int64
	size    int64
	nextH   int64
	hdr     [blockRecordHeaderLen]byte
	closed  bool

	buf    []byte
	bufOff int64
	bufLen int
}

// OpenContiguousSeq positions a sequential reader so the next Next() is startHeight.
func (s *RawBlockStore) OpenContiguousSeq(startHeight int64) (*ContiguousSeq, error) {
	if s == nil {
		return nil, fmt.Errorf("nil raw block store")
	}
	if s.opts.Layout != BlockLayoutBundled {
		return nil, fmt.Errorf("contiguous seq requires bundled layout")
	}
	if startHeight < 0 {
		startHeight = 0
	}
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	files, err := s.bundledFileList()
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no bundled blk files")
	}
	q := &ContiguousSeq{dir: dir, files: files}
	if err := q.openFile(0); err != nil {
		return nil, err
	}
	if err := q.skipTo(startHeight); err != nil {
		q.Close()
		return nil, err
	}
	return q, nil
}

// OpenContiguousSeqAt positions the reader at startHeight using the block locator.
// Wallet history catch-up used to read every record header from height 0, so a
// cursor at 3.3M sat still for many minutes before the first persist.
func (s *RawBlockStore) OpenContiguousSeqAt(startHeight int64, hash [32]byte) (*ContiguousSeq, error) {
	if s == nil {
		return nil, fmt.Errorf("nil raw block store")
	}
	if startHeight <= 0 {
		return s.OpenContiguousSeq(0)
	}
	loc, ok, err := s.lookupBlockLocator(hash)
	if err != nil || !ok || loc.FileNum == perFileLocatorNum || loc.RecordLen == 0 {
		return s.OpenContiguousSeq(startHeight)
	}
	if s.opts.Layout != BlockLayoutBundled {
		return nil, fmt.Errorf("contiguous seq requires bundled layout")
	}
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	files, err := s.bundledFileList()
	if err != nil {
		return nil, err
	}
	q := &ContiguousSeq{dir: dir, files: files}
	if err := q.seekRecord(loc.FileNum, loc.Offset, startHeight); err != nil {
		q.Close()
		return s.OpenContiguousSeq(startHeight)
	}
	return q, nil
}

// OpenContiguousSeqIfLocated is OpenContiguousSeqAt without the genesis scan fallback.
// ConnectBlock replay calls this on every batch; scanning blk*.dat from height 0
// just to position the reader froze UTXO catch-up.
func (s *RawBlockStore) OpenContiguousSeqIfLocated(startHeight int64, hash [32]byte) (*ContiguousSeq, error) {
	if s == nil {
		return nil, fmt.Errorf("nil raw block store")
	}
	if startHeight < 0 {
		return nil, fmt.Errorf("negative height")
	}
	if s.opts.Layout != BlockLayoutBundled {
		return nil, fmt.Errorf("contiguous seq requires bundled layout")
	}
	loc, ok, err := s.lookupBlockLocator(hash)
	if err != nil || !ok || loc.FileNum == perFileLocatorNum || loc.RecordLen == 0 {
		return nil, fmt.Errorf("block locator missing")
	}
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	files, err := s.bundledFileList()
	if err != nil {
		return nil, err
	}
	q := &ContiguousSeq{dir: dir, files: files}
	if err := q.seekRecord(loc.FileNum, loc.Offset, startHeight); err != nil {
		q.Close()
		return nil, err
	}
	return q, nil
}

// OpenContiguousSeqAtPos resumes a walk at a record position from Position.
// File order is not height order once holes were refilled, so a height
// cursor cannot locate where a record walk stopped.
func (s *RawBlockStore) OpenContiguousSeqAtPos(fileNum uint32, offset int64) (*ContiguousSeq, error) {
	if s == nil {
		return nil, fmt.Errorf("nil raw block store")
	}
	if s.opts.Layout != BlockLayoutBundled {
		return nil, fmt.Errorf("contiguous seq requires bundled layout")
	}
	if offset < 0 {
		return nil, fmt.Errorf("negative offset")
	}
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	files, err := s.bundledFileList()
	if err != nil {
		return nil, err
	}
	q := &ContiguousSeq{dir: dir, files: files}
	idx := -1
	for i, n := range files {
		if n == fileNum {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("bundled file %d not found", fileNum)
	}
	if err := q.openFile(idx); err != nil {
		return nil, err
	}
	if offset > q.size {
		q.Close()
		return nil, fmt.Errorf("bundled offset %d outside file", offset)
	}
	q.off = offset
	return q, nil
}

// Position is the blk file number and offset of the record Next reads next.
func (q *ContiguousSeq) Position() (fileNum uint32, offset int64, ok bool) {
	if q == nil || q.closed || q.fileIdx < 0 || q.fileIdx >= len(q.files) {
		return 0, 0, false
	}
	return q.files[q.fileIdx], q.off, true
}

func (q *ContiguousSeq) seekRecord(fileNum uint32, offset uint64, height int64) error {
	idx := -1
	for i, n := range q.files {
		if n == fileNum {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("bundled file %d not found", fileNum)
	}
	if err := q.openFile(idx); err != nil {
		return err
	}
	if int64(offset) >= q.size {
		return fmt.Errorf("bundled offset %d outside file", offset)
	}
	q.off = int64(offset)
	q.nextH = height
	q.bufLen = 0
	return nil
}

func (q *ContiguousSeq) openFile(idx int) error {
	if q.f != nil {
		_ = q.f.Close()
		q.f = nil
	}
	q.bufLen = 0
	if idx < 0 || idx >= len(q.files) {
		return io.EOF
	}
	path := bundledBlkPath(q.dir, q.files[idx])
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	q.f = f
	q.fileIdx = idx
	q.off = 0
	q.size = st.Size()
	return nil
}

const contiguousSeqBufSize = 2 * 1024 * 1024 // 2 MB sequential read buffer

func (q *ContiguousSeq) readAtBuf(dst []byte, off int64) error {
	need := len(dst)
	if need == 0 {
		return nil
	}
	if q.bufLen > 0 && off >= q.bufOff && off+int64(need) <= q.bufOff+int64(q.bufLen) {
		start := int(off - q.bufOff)
		copy(dst, q.buf[start:start+need])
		return nil
	}
	if need >= contiguousSeqBufSize {
		_, err := q.f.ReadAt(dst, off)
		return err
	}
	if cap(q.buf) < contiguousSeqBufSize {
		q.buf = make([]byte, contiguousSeqBufSize)
	} else {
		q.buf = q.buf[:contiguousSeqBufSize]
	}
	avail := q.size - off
	toRead := int64(contiguousSeqBufSize)
	if toRead > avail {
		toRead = avail
	}
	if toRead < int64(need) {
		return io.ErrUnexpectedEOF
	}
	n, err := q.f.ReadAt(q.buf[:toRead], off)
	if err != nil && n < need {
		return err
	}
	q.bufOff = off
	q.bufLen = n
	copy(dst, q.buf[:need])
	return nil
}

// NextHeight returns the height of the next record that Next() will return.
func (q *ContiguousSeq) NextHeight() int64 {
	if q == nil {
		return -1
	}
	return q.nextH
}

// SkipTo positions the reader at targetHeight without decoding block bodies.
func (q *ContiguousSeq) SkipTo(targetHeight int64) error {
	if q == nil || q.closed {
		return fmt.Errorf("contiguous seq closed")
	}
	return q.skipTo(targetHeight)
}

func (q *ContiguousSeq) skipTo(startHeight int64) error {
	for q.nextH < startHeight {
		n, err := q.readHeader()
		if err != nil {
			return err
		}
		q.off += n
		q.nextH++
	}
	return nil
}

func (q *ContiguousSeq) readHeader() (recLen int64, err error) {
	for {
		if q.f == nil {
			return 0, io.EOF
		}
		if q.off+int64(blockRecordHeaderLen) > q.size {
			if err := q.openFile(q.fileIdx + 1); err != nil {
				return 0, err
			}
			continue
		}
		if err := q.readAtBuf(q.hdr[:], q.off); err != nil {
			return 0, err
		}
		if binary.LittleEndian.Uint32(q.hdr[0:4]) != blockRecordMagic {
			if err := q.openFile(q.fileIdx + 1); err != nil {
				return 0, err
			}
			continue
		}
		storedLen := binary.LittleEndian.Uint32(q.hdr[8:12])
		n := int64(blockRecordHeaderLen) + int64(storedLen)
		if storedLen == 0 || q.off+n > q.size {
			if err := q.openFile(q.fileIdx + 1); err != nil {
				return 0, err
			}
			continue
		}
		return n, nil
	}
}

// NextSelected reads the next record. keep decides whether the body is decoded.
// A false keep still advances past the record, using the sequential buffer, so a
// funding scan can skip blocks it does not need without seeking per hash.
// kept is false when the body was not decoded. io.EOF ends the walk.
func (q *ContiguousSeq) NextSelected(keep func(hash [32]byte) bool) (hash [32]byte, raw []byte, kept bool, err error) {
	if q == nil || q.closed {
		return hash, nil, false, fmt.Errorf("contiguous seq closed")
	}
	n, err := q.readHeader()
	if err != nil {
		return hash, nil, false, err
	}
	copy(hash[:], q.hdr[12:44])
	if keep != nil && !keep(hash) {
		q.off += n
		q.nextH++
		return hash, nil, false, nil
	}
	rec := make([]byte, n)
	if err := q.readAtBuf(rec, q.off); err != nil {
		return hash, nil, false, err
	}
	raw, err = decodeBlockRecord(rec, hash)
	if err != nil {
		return hash, nil, false, err
	}
	q.off += n
	q.nextH++
	return hash, raw, true, nil
}

// Next returns the payload at the current height and advances.
func (q *ContiguousSeq) Next() (height int64, hash [32]byte, raw []byte, err error) {
	if q == nil || q.closed {
		return 0, hash, nil, fmt.Errorf("contiguous seq closed")
	}
	n, err := q.readHeader()
	if err != nil {
		return 0, hash, nil, err
	}
	copy(hash[:], q.hdr[12:44])
	rec := make([]byte, n)
	if err := q.readAtBuf(rec, q.off); err != nil {
		return 0, hash, nil, err
	}
	raw, err = decodeBlockRecord(rec, hash)
	if err != nil {
		return 0, hash, nil, err
	}
	height = q.nextH
	q.off += n
	q.nextH++
	return height, hash, raw, nil
}

// Close releases the blk*.dat handle.
func (q *ContiguousSeq) Close() {
	if q == nil || q.closed {
		return
	}
	q.closed = true
	if q.f != nil {
		_ = q.f.Close()
		q.f = nil
	}
}
