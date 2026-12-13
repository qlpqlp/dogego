// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"fmt"
	"os"

	"dogego/chain"
	"dogego/wire"
)

const (
	// patchAuxInlineMaxTip avoids O(file) aux journal rewrites on every block when the header tip is huge.
	patchAuxInlineMaxTip = 16384
)

// shouldInlinePatchAux reports whether patching one height on block store is worth doing inline
// (vs batched BackfillAuxRange after bodies catch headers). Deep body IBD must never rewrite
// headers_aux.bin on the body frontier: PatchRecordAt reads and rewrites the whole file.
func shouldInlinePatchAux(net chain.Network, height, tip, contiguous int64) bool {
	_ = net
	_ = contiguous
	if height < 0 || tip < 0 {
		return false
	}
	if tip <= patchAuxInlineMaxTip {
		return true
	}
	return height >= tip-2048
}

// PatchAuxFromBlockAtHeight writes auxpow from a stored block into headers_aux.bin when the slot is still empty.
func PatchAuxFromBlockAtHeight(j *HeaderJournal, aux *HeaderAuxJournal, net chain.Network, height int64, contiguous int64, blockRaw []byte) (bool, error) {
	if j == nil || aux == nil || len(blockRaw) == 0 {
		return false, nil
	}
	h80, err := j.ReadHeaderAt(height)
	if err != nil {
		return false, err
	}
	if !wire.HeaderHasAuxPowVersion(h80) {
		return false, nil
	}
	tip, err := j.TipHeight()
	if err != nil {
		return false, err
	}
	if height < 0 || height > tip {
		return false, fmt.Errorf("patch aux height %d out of range (tip %d)", height, tip)
	}
	if !shouldInlinePatchAux(net, height, tip, contiguous) {
		return false, nil
	}
	blob, ok, err := wire.ExtractAuxPowBytesFromBlock(blockRaw)
	if err != nil {
		return false, fmt.Errorf("height %d: %w", height, err)
	}
	if !ok || len(blob) == 0 {
		return false, nil
	}
	return aux.PatchRecordAt(height, blob)
}

// PatchRecordAt replaces one empty aux record without loading the full journal into memory.
func (a *HeaderAuxJournal) PatchRecordAt(height int64, blob []byte) (bool, error) {
	if a == nil || height < 0 {
		return false, fmt.Errorf("patch aux: invalid journal or height %d", height)
	}
	encoded, err := encodeAuxRecord(blob)
	if err != nil {
		return false, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if height >= int64(len(a.offsets)) {
		return false, fmt.Errorf("patch aux height %d out of range (records %d)", height, len(a.offsets))
	}
	if len(blob) == 0 {
		return false, nil
	}
	if ok, handled, err := a.patchRecordAtTail(height, encoded); handled {
		return ok, err
	}
	data, err := os.ReadFile(a.path)
	if err != nil {
		return false, err
	}
	start := a.offsets[height]
	existing, err := decodeAuxRecord(data, start)
	if err != nil {
		return false, err
	}
	if len(existing) > 0 {
		return false, nil
	}
	if len(blob) == 0 {
		return false, nil
	}
	_, oldEnd, err := auxRecordBounds(data, start)
	if err != nil {
		return false, err
	}
	delta := int64(len(encoded)) - (oldEnd - start)
	out := make([]byte, 0, len(data)+int(delta))
	out = append(out, data[:start]...)
	out = append(out, encoded...)
	out = append(out, data[oldEnd:]...)
	if delta != 0 {
		for i := int(height) + 1; i < len(a.offsets); i++ {
			a.offsets[i] += delta
		}
	}
	tmp := a.path + ".patch"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return false, err
	}
	a.idxGen++
	a.persistOffsetIndexLocked()
	return true, nil
}

// patchAuxTailMaxBytes bounds the in-place tail shift; larger tails use the full rewrite.
const patchAuxTailMaxBytes = 16 << 20

// patchRecordAtTail patches one empty record by reading and rewriting only the bytes from that
// record to EOF (near-tip patches touch a few KB instead of the multi-GB journal). Caller holds a.mu.
// handled=false means the caller must use the full-file path.
func (a *HeaderAuxJournal) patchRecordAtTail(height int64, encoded []byte) (patched bool, handled bool, err error) {
	f, err := os.OpenFile(a.path, os.O_RDWR, 0o600)
	if err != nil {
		return false, false, nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, false, nil
	}
	start := a.offsets[height]
	if start < 0 || start >= st.Size() {
		return false, false, nil
	}
	var head [16]byte
	nr, _ := f.ReadAt(head[:], start)
	r := bytes.NewReader(head[:nr])
	n, rerr := wire.ReadCompactSize(r)
	if rerr != nil {
		return false, false, nil
	}
	oldEnd := start + int64(nr-r.Len()) + int64(n)
	if oldEnd > st.Size() {
		return false, false, nil
	}
	if n > 0 {
		return false, true, nil // already populated
	}
	tailLen := st.Size() - oldEnd
	if tailLen > patchAuxTailMaxBytes {
		return false, false, nil
	}
	tail := make([]byte, tailLen)
	if tailLen > 0 {
		if _, err := f.ReadAt(tail, oldEnd); err != nil {
			return false, false, nil
		}
	}
	buf := make([]byte, 0, len(encoded)+len(tail))
	buf = append(buf, encoded...)
	buf = append(buf, tail...)
	if _, err := f.WriteAt(buf, start); err != nil {
		return false, true, err
	}
	delta := int64(len(encoded)) - (oldEnd - start)
	if delta < 0 {
		if err := f.Truncate(start + int64(len(buf))); err != nil {
			return false, true, err
		}
	}
	if delta != 0 {
		for i := int(height) + 1; i < len(a.offsets); i++ {
			a.offsets[i] += delta
		}
		a.idxGen++
		a.persistOffsetIndexLocked()
	} else {
		a.scheduleOffsetIndexPersistLocked()
	}
	return true, true, nil
}

func encodeAuxRecord(blob []byte) ([]byte, error) {
	var rec bytes.Buffer
	if len(blob) == 0 {
		if err := wire.WriteCompactSize(&rec, 0); err != nil {
			return nil, err
		}
	} else {
		if err := wire.WriteCompactSize(&rec, uint64(len(blob))); err != nil {
			return nil, err
		}
		if _, err := rec.Write(blob); err != nil {
			return nil, err
		}
	}
	return rec.Bytes(), nil
}

func auxRecordBounds(data []byte, start int64) (int64, int64, error) {
	if start < 0 || start >= int64(len(data)) {
		return 0, 0, fmt.Errorf("aux offset %d out of range", start)
	}
	chunk := data[start:]
	r := bytes.NewReader(chunk)
	n, err := wire.ReadCompactSize(r)
	if err != nil {
		return 0, 0, err
	}
	prefixUsed := int64(len(chunk)) - int64(r.Len())
	end := start + prefixUsed + int64(n)
	if end > int64(len(data)) {
		return 0, 0, fmt.Errorf("aux truncated at %d", start)
	}
	return start, end, nil
}
