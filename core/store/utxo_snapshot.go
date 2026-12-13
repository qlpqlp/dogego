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
)

const (
	utxoSnapshotMagic     = "DGUT"
	utxoSnapshotVersion   = uint32(2)
	utxoSnapshotVersionV1 = uint32(1)
)

// UtxoSnapshotPath is the on-disk UTXO cache file under a chain data directory (not Core chainstate).
func UtxoSnapshotPath(chainRoot string) string {
	return filepath.Join(chainRoot, "utxo.cache")
}

// PurgeStaleUtxoSnapshotTemps removes incomplete utxo.cache.tmp left by interrupted SaveSnapshot.
func PurgeStaleUtxoSnapshotTemps(chainDir string) (int, error) {
	if chainDir == "" {
		return 0, nil
	}
	tmp := UtxoSnapshotPath(chainDir) + ".tmp"
	if err := os.Remove(tmp); err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	return 1, nil
}

// utxoSnapshotChunk is one encoded slab of v2 records (fixed 57 bytes + script).
const utxoSnapshotChunk = 32 << 20

// encodeUtxoSnapshotLocked serialises every coin into pointer-free byte slabs under
// the caller's read lock. Cloning the map used to double the chainstate heap (3 GB →
// 6 GB) and sat on the memory limit; the encoded form is ~40% of the map and GC-neutral.
func (u *UtxoCache) encodeUtxoSnapshotLocked() (tip int64, n uint64, chunks [][]byte) {
	tip = u.tipHeight
	n = uint64(len(u.coins))
	buf := make([]byte, 0, utxoSnapshotChunk)
	var fixed [57]byte
	var scratch [utxoInlineScript]byte
	for k, c := range u.coins {
		pk := u.pkScriptLocked(k, &c, &scratch, false)
		copy(fixed[0:36], k[:])
		binary.LittleEndian.PutUint64(fixed[36:44], uint64(c.value))
		binary.LittleEndian.PutUint64(fixed[44:52], uint64(c.height))
		if c.coinbase() {
			fixed[52] = 1
		} else {
			fixed[52] = 0
		}
		binary.LittleEndian.PutUint32(fixed[53:57], uint32(len(pk)))
		if len(buf)+57+len(pk) > cap(buf) {
			chunks = append(chunks, buf)
			buf = make([]byte, 0, utxoSnapshotChunk)
		}
		buf = append(buf, fixed[:]...)
		buf = append(buf, pk...)
	}
	if len(buf) > 0 {
		chunks = append(chunks, buf)
	}
	return tip, n, chunks
}

// SaveSnapshot persists the UTXO set. For the disk-backed chainstate this flushes the
// dirty working set into Pebble (the legacy utxo.cache file is no longer written);
// the in-memory cache still writes the utxo.cache file at path (atomic replace).
func (u *UtxoCache) SaveSnapshot(path string) error {
	if u == nil {
		return fmt.Errorf("utxo snapshot: nil cache")
	}
	if u.DiskBacked() {
		return u.Flush()
	}
	u.mu.RLock()
	tip, n, chunks := u.encodeUtxoSnapshotLocked()
	u.mu.RUnlock()
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 4<<20)
	if err := writeUtxoSnapshotChunks(bw, tip, n, chunks); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	chunks = nil
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

// LoadUtxoSnapshot loads a cache from path; returns nil, nil when the file is absent.
func LoadUtxoSnapshot(path string) (*UtxoCache, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	st, _ := f.Stat()
	var total int64
	if st != nil {
		total = st.Size()
	}
	SetBootStatus(BootStatus{
		Stage:      "utxo",
		File:       filepath.Base(path),
		BytesTotal: total,
		Detail:     "Loading UTXO snapshot (spendable chainstate)",
	})
	u, err := readUtxoSnapshot(f, total)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func writeUtxoSnapshotChunks(bw *bufio.Writer, tip int64, n uint64, chunks [][]byte) error {
	var hdr [24]byte
	copy(hdr[0:4], utxoSnapshotMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], utxoSnapshotVersion)
	binary.LittleEndian.PutUint64(hdr[8:16], uint64(tip))
	binary.LittleEndian.PutUint64(hdr[16:24], n)
	if _, err := bw.Write(hdr[:]); err != nil {
		return err
	}
	for i := range chunks {
		if _, err := bw.Write(chunks[i]); err != nil {
			return err
		}
		chunks[i] = nil // release the slab as soon as it is on disk
	}
	return bw.Flush()
}

// snapshotChunkReader provides zero-allocation contiguous buffered sequential reads.
type snapshotChunkReader struct {
	r    io.Reader
	buf  []byte
	head int
	tail int
}

func newSnapshotChunkReader(r io.Reader, bufSize int) *snapshotChunkReader {
	if bufSize < 64*1024 {
		bufSize = 64 * 1024
	}
	return &snapshotChunkReader{
		r:   r,
		buf: make([]byte, bufSize),
	}
}

func (cr *snapshotChunkReader) readBytes(n int) ([]byte, error) {
	if cr.tail-cr.head >= n {
		res := cr.buf[cr.head : cr.head+n]
		cr.head += n
		return res, nil
	}
	rem := cr.tail - cr.head
	if rem > 0 && cr.head > 0 {
		copy(cr.buf, cr.buf[cr.head:cr.tail])
	}
	cr.head = 0
	cr.tail = rem

	if n > len(cr.buf) {
		newCap := len(cr.buf) * 2
		if newCap < n {
			newCap = n + 64*1024
		}
		newBuf := make([]byte, newCap)
		copy(newBuf, cr.buf[:cr.tail])
		cr.buf = newBuf
	}

	for cr.tail-cr.head < n {
		nr, err := cr.r.Read(cr.buf[cr.tail:])
		cr.tail += nr
		if err != nil {
			if err == io.EOF && cr.tail-cr.head < n {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}

	res := cr.buf[cr.head : cr.head+n]
	cr.head += n
	return res, nil
}

func readUtxoSnapshot(r io.Reader, fileSize int64) (*UtxoCache, error) {
	cr := newSnapshotChunkReader(r, 16<<20)
	hdr, err := cr.readBytes(24)
	if err != nil {
		return nil, err
	}
	if string(hdr[0:4]) != utxoSnapshotMagic {
		return nil, fmt.Errorf("utxo snapshot: bad magic")
	}
	ver := binary.LittleEndian.Uint32(hdr[4:8])
	if ver != utxoSnapshotVersion && ver != utxoSnapshotVersionV1 {
		return nil, fmt.Errorf("utxo snapshot: unsupported version %d", ver)
	}
	tip := int64(binary.LittleEndian.Uint64(hdr[8:16]))
	n := binary.LittleEndian.Uint64(hdr[16:24])

	u := &UtxoCache{tipHeight: tip, coins: newUtxoCoinMap(n)}

	fixedLen := 57
	if ver < utxoSnapshotVersion {
		fixedLen = 56
	}
	for i := uint64(0); i < n; i++ {
		fixed, err := cr.readBytes(fixedLen)
		if err != nil {
			return nil, err
		}
		var k [36]byte
		copy(k[:], fixed[0:36])
		var e UtxoEntry
		e.Value = int64(binary.LittleEndian.Uint64(fixed[36:44]))
		e.Height = int64(binary.LittleEndian.Uint64(fixed[44:52]))
		var slen uint32
		if ver >= utxoSnapshotVersion {
			e.Coinbase = fixed[52] != 0
			slen = binary.LittleEndian.Uint32(fixed[53:57])
		} else {
			slen = binary.LittleEndian.Uint32(fixed[52:56])
		}
		if slen > 10_000 {
			return nil, fmt.Errorf("utxo snapshot: script too large")
		}
		if slen > 0 {
			// Aliases the read buffer; setLocked copies inline (≤40 B) or into longPk.
			e.PkScript, err = cr.readBytes(int(slen))
			if err != nil {
				return nil, err
			}
		}
		u.setLocked(k, e)
		if n > 0 && (i&0x3ffff == 0 || i+1 == n) {
			pct := i + 1
			SetBootStatus(BootStatus{
				Stage:      "utxo",
				File:       "utxo.cache",
				BytesDone:  int64(float64(fileSize) * float64(pct) / float64(n)),
				BytesTotal: fileSize,
				ItemsDone:  pct,
				ItemsTotal: n,
				Detail:     fmt.Sprintf("Loading UTXO snapshot · %d / %d outputs", pct, n),
			})
		}
	}
	u.publishLocked()
	return u, nil
}
