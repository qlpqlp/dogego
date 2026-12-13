// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"dogego/wire"
)

// missScripts is a test-only stand-in for a large imported address set.
type missScripts struct {
	p2pkh map[[20]byte]struct{}
}

func (m *missScripts) SpendsOutpoint([]byte, uint32) bool { return false }

func (m *missScripts) TracksScript(pk []byte) bool {
	if len(pk) != 25 || pk[0] != 0x76 || pk[1] != 0xa9 || pk[2] != 0x14 || pk[23] != 0x88 || pk[24] != 0xac {
		return false
	}
	var h [20]byte
	copy(h[:], pk[3:23])
	_, ok := m.p2pkh[h]
	return ok
}

type oneScript struct{ want []byte }

func (o oneScript) SpendsOutpoint([]byte, uint32) bool { return false }

func (o oneScript) TracksScript(pk []byte) bool { return bytes.Equal(pk, o.want) }

// TestLiveBlockWalkerAgreesWithParser reads stored mainnet bodies when
// DOGEGO_DATADIR is set and checks the rescan walk against a full decode.
// CI leaves the variable unset and skips.
func TestLiveBlockWalkerAgreesWithParser(t *testing.T) {
	dir := os.Getenv("DOGEGO_DATADIR")
	if dir == "" {
		t.Skip("DOGEGO_DATADIR not set")
	}
	matches, err := filepath.Glob(filepath.Join(dir, "rawblocks", "blk*.dat"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) == 0 {
		t.Fatal("no blk*.dat under rawblocks")
	}
	newest := matches[0]
	for _, p := range matches[1:] {
		if p > newest {
			newest = p
		}
	}
	bodies, err := readBundledBodies(newest, 256)
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) == 0 {
		t.Fatal("no bodies")
	}
	miss := &missScripts{p2pkh: make(map[[20]byte]struct{}, 4000)}
	for i := 0; i < 4000; i++ {
		var h [20]byte
		h[0] = byte(i)
		h[1] = byte(i >> 8)
		h[19] = 0xa5
		miss.p2pkh[h] = struct{}{}
	}
	var nbytes int
	start := time.Now()
	for i, raw := range bodies {
		var want []byte
		if err := wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
			for _, o := range tx.Vout {
				if len(o.PkScript) > 0 && want == nil {
					want = append([]byte(nil), o.PkScript...)
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("body %d parse: %v", i, err)
		}
		hit, err := wire.BlockTouchesWallet(raw, oneScript{want: want})
		if err != nil {
			t.Fatalf("body %d walk: %v", i, err)
		}
		if want != nil && !hit {
			t.Fatalf("body %d walker missed an output script", i)
		}
		missHit, err := wire.BlockTouchesWallet(raw, miss)
		if err != nil {
			t.Fatalf("body %d miss walk: %v", i, err)
		}
		if missHit {
			t.Fatalf("body %d matched the synthetic address set", i)
		}
		nbytes += len(raw)
	}
	elapsed := time.Since(start)
	t.Logf("%d bodies, %d bytes, %s, %.0f blocks/s", len(bodies), nbytes, elapsed, float64(len(bodies))/elapsed.Seconds())

	sort.Strings(matches)
	full := matches[len(matches)*55/100]
	n, nb, elapsed, err := timeMissWalk(full, miss)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("miss walk %s: %d blocks, %.1f MB, %s, %.0f blocks/s, %.0f MB/s", filepath.Base(full), n, float64(nb)/(1<<20), elapsed, float64(n)/elapsed.Seconds(), float64(nb)/elapsed.Seconds()/(1<<20))
}

func readBundledBodies(path string, limit int) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var out [][]byte
	var off int64
	hdr := make([]byte, blockRecordHeaderLen)
	for off+int64(blockRecordHeaderLen) <= info.Size() && len(out) < limit {
		if _, err := f.ReadAt(hdr, off); err != nil {
			return nil, err
		}
		if binary.LittleEndian.Uint32(hdr[0:4]) != blockRecordMagic {
			break
		}
		storedLen := binary.LittleEndian.Uint32(hdr[8:12])
		recLen := int64(blockRecordHeaderLen) + int64(storedLen)
		if storedLen == 0 || off+recLen > info.Size() {
			break
		}
		rec := make([]byte, recLen)
		if _, err := f.ReadAt(rec, off); err != nil {
			return nil, err
		}
		var hash [32]byte
		copy(hash[:], rec[12:44])
		raw, err := decodeBlockRecord(rec, hash)
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
		off += recLen
	}
	return out, nil
}

func timeMissWalk(path string, p wire.BlockWalletProbe) (n int, nbytes int, elapsed time.Duration, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, 0, 0, err
	}
	start := time.Now()
	var off int64
	hdr := make([]byte, blockRecordHeaderLen)
	for off+int64(blockRecordHeaderLen) <= info.Size() {
		if _, err := f.ReadAt(hdr, off); err != nil {
			return n, nbytes, 0, err
		}
		if binary.LittleEndian.Uint32(hdr[0:4]) != blockRecordMagic {
			break
		}
		storedLen := binary.LittleEndian.Uint32(hdr[8:12])
		recLen := int64(blockRecordHeaderLen) + int64(storedLen)
		if storedLen == 0 || off+recLen > info.Size() {
			break
		}
		rec := make([]byte, recLen)
		if _, err := f.ReadAt(rec, off); err != nil {
			return n, nbytes, 0, err
		}
		var hash [32]byte
		copy(hash[:], rec[12:44])
		raw, err := decodeBlockRecord(rec, hash)
		if err != nil {
			return n, nbytes, 0, err
		}
		if _, err := wire.BlockTouchesWallet(raw, p); err != nil {
			return n, nbytes, 0, err
		}
		n++
		nbytes += len(raw)
		off += recLen
	}
	return n, nbytes, time.Since(start), nil
}
