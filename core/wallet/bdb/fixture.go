// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package bdb

import (
	"encoding/binary"
	"fmt"
	"os"
)

// WriteFixtureWallet writes a minimal Core-style Berkeley DB wallet.dat containing kv pairs.
// Used by tests and offline migration certification fixtures (not for production wallets).
func WriteFixtureWallet(path string, kv map[string][]byte) error {
	const pageSize = 512
	const (
		outerMetaPageNum = 0
		outerRootPage    = 1
		innerMetaPageNum = 2
		dataLeafPage     = 3
		lastPage         = 3
	)
	pages := make([][]byte, lastPage+1)
	for i := range pages {
		pages[i] = make([]byte, pageSize)
	}
	writeMetaPage(pages[outerMetaPageNum], outerMetaPageNum, outerRootPage, lastPage)
	writeMetaPage(pages[innerMetaPageNum], innerMetaPageNum, dataLeafPage, lastPage)

	mainRef := make([]byte, 4)
	binary.BigEndian.PutUint32(mainRef, innerMetaPageNum)
	pages[outerRootPage] = writeLeafPage(outerRootPage, [][2][]byte{
		{[]byte(subDBName), mainRef},
	})

	var pairs [][2][]byte
	for k, v := range kv {
		pairs = append(pairs, [2][]byte{[]byte(k), v})
	}
	pages[dataLeafPage] = writeLeafPage(dataLeafPage, pairs)

	var file []byte
	for _, p := range pages {
		file = append(file, p...)
	}
	if err := os.WriteFile(path, file, 0o600); err != nil {
		return err
	}
	return nil
}

func writeMetaPage(page []byte, pageNum, rootPage, lastPage int) {
	binary.LittleEndian.PutUint32(page[4:8], 1) // flushed LSN offset
	binary.LittleEndian.PutUint32(page[8:12], uint32(pageNum))
	binary.LittleEndian.PutUint32(page[12:16], btreeMagic)
	binary.LittleEndian.PutUint32(page[16:20], dbVersion)
	binary.LittleEndian.PutUint32(page[20:24], 512)
	page[25] = btreeMeta
	binary.LittleEndian.PutUint32(page[32:36], uint32(lastPage))
	binary.LittleEndian.PutUint32(page[48:52], btreeSubDBFlag)
	binary.LittleEndian.PutUint32(page[88:92], uint32(rootPage))
}

func writeLeafPage(pageNum int, pairs [][2][]byte) []byte {
	page := make([]byte, 512)
	binary.LittleEndian.PutUint32(page[4:8], 1)
	binary.LittleEndian.PutUint32(page[8:12], uint32(pageNum))
	page[24] = 1
	page[25] = btreeLeaf

	var blobs [][]byte
	for _, pair := range pairs {
		blobs = append(blobs, pair[0], pair[1])
	}
	pos := 512
	offsets := make([]uint16, len(blobs))
	for i := len(blobs) - 1; i >= 0; i-- {
		data := blobs[i]
		size := 3 + len(data)
		pos -= size
		if pos < pageHeaderSize+len(blobs)*2 {
			panic("bdb fixture: page overflow")
		}
		binary.LittleEndian.PutUint16(page[pos:pos+2], uint16(len(data)))
		page[pos+2] = recordKeyData
		copy(page[pos+3:], data)
		offsets[i] = uint16(pos)
	}
	binary.LittleEndian.PutUint16(page[20:22], uint16(len(blobs)))
	for i, off := range offsets {
		binary.LittleEndian.PutUint16(page[pageHeaderSize+i*2:], off)
	}
	return page
}

// FixtureRoundTrip checks that OpenKV returns the same pairs written by WriteFixtureWallet.
func FixtureRoundTrip(path string, kv map[string][]byte) error {
	if err := WriteFixtureWallet(path, kv); err != nil {
		return err
	}
	got, err := OpenKV(path)
	if err != nil {
		return err
	}
	if len(got) != len(kv) {
		return fmt.Errorf("kv count got=%d want=%d", len(got), len(kv))
	}
	for k, want := range kv {
		g, ok := got[k]
		if !ok {
			return fmt.Errorf("missing key %q", k)
		}
		if string(g) != string(want) {
			return fmt.Errorf("value mismatch for %q", k)
		}
	}
	return nil
}

func writeInternalPage(pageNum, childPage int) []byte {
	page := make([]byte, 512)
	binary.LittleEndian.PutUint32(page[4:8], 1)
	binary.LittleEndian.PutUint32(page[8:12], uint32(pageNum))
	page[24] = 2
	page[25] = btreeInternal
	key := []byte("k")
	rec := make([]byte, 3+9+len(key))
	binary.LittleEndian.PutUint16(rec[0:2], uint16(len(key)))
	rec[2] = recordKeyData
	binary.LittleEndian.PutUint32(rec[4:8], uint32(childPage))
	binary.LittleEndian.PutUint32(rec[8:12], 1)
	copy(rec[12:], key)
	pos := 512 - len(rec)
	copy(page[pos:], rec)
	binary.LittleEndian.PutUint16(page[20:22], 1)
	binary.LittleEndian.PutUint16(page[pageHeaderSize:], uint16(pos))
	return page
}

func writeOverflowPage(pageNum int, payload []byte) []byte {
	page := make([]byte, 512)
	binary.LittleEndian.PutUint32(page[4:8], 1)
	binary.LittleEndian.PutUint32(page[8:12], uint32(pageNum))
	binary.LittleEndian.PutUint16(page[22:24], uint16(len(payload)))
	page[25] = overflowData
	copy(page[pageHeaderSize:], payload)
	return page
}

func writeLeafOverflow(pageNum int, key string, overflowPage int, payload []byte) []byte {
	page := make([]byte, 512)
	binary.LittleEndian.PutUint32(page[4:8], 1)
	binary.LittleEndian.PutUint32(page[8:12], uint32(pageNum))
	page[24] = 1
	page[25] = btreeLeaf
	keyRec := make([]byte, 3+len(key))
	binary.LittleEndian.PutUint16(keyRec[0:2], uint16(len(key)))
	keyRec[2] = recordKeyData
	copy(keyRec[3:], key)
	ov := make([]byte, 12)
	ov[2] = recordOverflowData
	binary.LittleEndian.PutUint32(ov[4:8], uint32(overflowPage))
	binary.LittleEndian.PutUint32(ov[8:12], uint32(len(payload)))
	records := [][]byte{keyRec, ov}
	pos := 512
	offsets := make([]uint16, len(records))
	for i := len(records) - 1; i >= 0; i-- {
		pos -= len(records[i])
		copy(page[pos:], records[i])
		offsets[i] = uint16(pos)
	}
	binary.LittleEndian.PutUint16(page[20:22], uint16(len(records)))
	for i, off := range offsets {
		binary.LittleEndian.PutUint16(page[pageHeaderSize+i*2:], off)
	}
	return page
}
