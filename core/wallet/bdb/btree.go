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

const (
	pageHeaderSize = 26
	outerMetaPage  = 0

	btreeInternal = 3
	btreeLeaf     = 5
	overflowData  = 7
	btreeMeta     = 9

	recordKeyData             = 1
	recordOverflowData        = 3
	recordDelete              = 0x80
	btreeSubDBFlag            = 0x20
	btreeMagic         uint32 = 0x00053162
	dbVersion          uint32 = 9
	subDBName                 = "main"
)

// OpenKV reads all key-value pairs from a Core-style Berkeley DB btree wallet.dat (read-only).
func OpenKV(path string) (map[string][]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) < pageHeaderSize {
		return nil, fmt.Errorf("bdb: file too small")
	}
	pageSize := binary.LittleEndian.Uint32(raw[20:24])
	if pageSize < 512 || pageSize > 65536 || pageSize&(pageSize-1) != 0 {
		return nil, fmt.Errorf("bdb: invalid page size %d", pageSize)
	}
	nPages := len(raw) / int(pageSize)
	if nPages < 1 {
		return nil, fmt.Errorf("bdb: file too small")
	}
	pages := make([][]byte, nPages)
	for i := 0; i < nPages; i++ {
		pages[i] = raw[i*int(pageSize) : (i+1)*int(pageSize)]
	}
	outerMeta, err := parseMetaPage(pages[outerMetaPage], 0)
	if err != nil {
		return nil, err
	}
	if outerMeta.lastPgno < 0 || outerMeta.lastPgno >= nPages {
		return nil, fmt.Errorf("bdb: last page %d does not fit in the file", outerMeta.lastPgno)
	}
	if len(raw)%int(pageSize) == 0 && outerMeta.lastPgno != nPages-1 {
		return nil, fmt.Errorf("bdb: last page %d does not match file size", outerMeta.lastPgno)
	}
	for i := 0; i <= outerMeta.lastPgno; i++ {
		if err := checkFlushedPage(pages[i], i); err != nil {
			return nil, err
		}
	}
	if outerMeta.root < 0 || outerMeta.root >= len(pages) {
		return nil, fmt.Errorf("bdb: outer root out of range")
	}
	root, err := dumpPage(pages[outerMeta.root])
	if err != nil {
		return nil, err
	}
	if root.pgType != btreeLeaf || len(root.entries) != 2 {
		return nil, fmt.Errorf("bdb: unexpected outer root")
	}
	if string(root.entries[0].data) != subDBName {
		return nil, fmt.Errorf("bdb: missing main subdatabase")
	}
	if len(root.entries[1].data) != 4 {
		return nil, fmt.Errorf("bdb: bad inner meta page ref")
	}
	innerMetaPage := int(binary.BigEndian.Uint32(root.entries[1].data))
	if innerMetaPage < 0 || innerMetaPage >= len(pages) {
		return nil, fmt.Errorf("bdb: inner meta page out of range")
	}
	innerMeta, err := parseMetaPage(pages[innerMetaPage], innerMetaPage)
	if err != nil {
		return nil, err
	}
	if innerMeta.root < 0 || innerMeta.root >= len(pages) {
		return nil, fmt.Errorf("bdb: inner root out of range")
	}
	rootInfo, err := dumpPage(pages[innerMeta.root])
	if err != nil {
		return nil, err
	}
	type walk struct{ page, level int }
	queue := []walk{{innerMeta.root, rootInfo.level}}
	seen := map[int]bool{}
	kv := make(map[string][]byte)
	for len(queue) > 0 {
		curr := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if curr.page < 0 || curr.page >= len(pages) {
			return nil, fmt.Errorf("bdb: page %d out of range", curr.page)
		}
		if seen[curr.page] {
			return nil, fmt.Errorf("bdb: page %d repeated", curr.page)
		}
		seen[curr.page] = true
		info, err := dumpPage(pages[curr.page])
		if err != nil {
			return nil, err
		}
		if info.level != curr.level {
			return nil, fmt.Errorf("bdb: page %d level %d, want %d", curr.page, info.level, curr.level)
		}
		switch info.pgType {
		case btreeInternal:
			if curr.level < 2 {
				return nil, fmt.Errorf("bdb: internal page %d at level %d", curr.page, curr.level)
			}
			for _, e := range info.entries {
				queue = append(queue, walk{e.pageNum, curr.level - 1})
			}
		case btreeLeaf:
			if curr.level != 1 {
				return nil, fmt.Errorf("bdb: leaf page %d is not at level 1", curr.page)
			}
			pairs, err := extractKVPairs(info, pages)
			if err != nil {
				return nil, err
			}
			for k, v := range pairs {
				kv[k] = v
			}
		default:
			return nil, fmt.Errorf("bdb: unexpected page type %d at %d", info.pgType, curr.page)
		}
	}
	return kv, nil
}

type pageEntry struct {
	recordType uint8
	data       []byte
	pageNum    int
	itemLen    int
}

type pageInfo struct {
	pgType   uint8
	level    int
	nextPage int
	entries  []pageEntry
	overflow []byte
}

type metaInfo struct {
	root     int
	lastPgno int
}

func checkFlushedPage(page []byte, index int) error {
	if len(page) < pageHeaderSize {
		return fmt.Errorf("bdb: page %d too short", index)
	}
	lsnFile := binary.LittleEndian.Uint32(page[0:4])
	lsnOff := binary.LittleEndian.Uint32(page[4:8])
	if lsnFile != 0 || lsnOff != 1 {
		return fmt.Errorf("bdb: wallet.dat was not cleanly closed. Open it in Dogecoin Core, quit Core, then import the file again")
	}
	if int(binary.LittleEndian.Uint32(page[8:12])) != index {
		return fmt.Errorf("bdb: page number mismatch at %d", index)
	}
	return nil
}

func parseMetaPage(page []byte, expectPage int) (*metaInfo, error) {
	if len(page) < 92 {
		return nil, fmt.Errorf("bdb: meta page too short")
	}
	if err := checkFlushedPage(page, expectPage); err != nil {
		return nil, err
	}
	magic := binary.LittleEndian.Uint32(page[12:16])
	version := binary.LittleEndian.Uint32(page[16:20])
	if magic != btreeMagic {
		return nil, fmt.Errorf("bdb: bad magic 0x%x", magic)
	}
	if version != dbVersion {
		return nil, fmt.Errorf("bdb: unsupported db version %d", version)
	}
	if page[24] != 0 {
		return nil, fmt.Errorf("bdb: file encryption is not supported")
	}
	// BDB 4.8 meta layout: page type is byte 25. Byte 28 starts the free-list
	// page number, which is 0 on a normal Dogecoin Core wallet.dat.
	if page[25] != btreeMeta {
		return nil, fmt.Errorf("bdb: not a btree meta page")
	}
	if binary.LittleEndian.Uint32(page[48:52]) != btreeSubDBFlag {
		return nil, fmt.Errorf("bdb: not a Core wallet subdatabase")
	}
	lastPgno := int(binary.LittleEndian.Uint32(page[32:36]))
	root := int(binary.LittleEndian.Uint32(page[88:92]))
	return &metaInfo{root: root, lastPgno: lastPgno}, nil
}

func dumpPage(data []byte) (pageInfo, error) {
	if len(data) < pageHeaderSize {
		return pageInfo{}, fmt.Errorf("bdb: page too short")
	}
	entries := int(binary.LittleEndian.Uint16(data[20:22]))
	hfOffset := int(binary.LittleEndian.Uint16(data[22:24]))
	pgType := data[25]
	out := pageInfo{
		pgType:   pgType,
		level:    int(data[24]),
		nextPage: int(binary.LittleEndian.Uint32(data[16:20])),
	}
	if pgType == overflowData {
		if hfOffset < 0 || pageHeaderSize+hfOffset > len(data) {
			return pageInfo{}, fmt.Errorf("bdb: bad overflow length")
		}
		out.overflow = append([]byte(nil), data[pageHeaderSize:pageHeaderSize+hfOffset]...)
		return out, nil
	}
	if entries < 0 || pageHeaderSize+entries*2 > len(data) {
		return pageInfo{}, fmt.Errorf("bdb: bad entry count %d", entries)
	}
	offsets := make([]int, entries)
	for i := 0; i < entries; i++ {
		off := pageHeaderSize + i*2
		offsets[i] = int(binary.LittleEndian.Uint16(data[off : off+2]))
	}
	for _, off := range offsets {
		if off < 0 || off+3 > len(data) {
			return pageInfo{}, fmt.Errorf("bdb: record offset out of range")
		}
		eLen := int(binary.LittleEndian.Uint16(data[off : off+2]))
		rawType := data[off+2]
		if rawType&recordDelete != 0 {
			continue
		}
		body := off + 3
		e := pageEntry{recordType: rawType}
		switch pgType {
		case btreeInternal:
			if rawType != recordKeyData {
				continue
			}
			if body+5 > len(data) {
				return pageInfo{}, fmt.Errorf("bdb: internal record truncated")
			}
			e.pageNum = int(binary.LittleEndian.Uint32(data[body+1 : body+5]))
		case btreeLeaf:
			switch rawType {
			case recordKeyData:
				if eLen < 0 || body+eLen > len(data) {
					return pageInfo{}, fmt.Errorf("bdb: leaf record truncated")
				}
				e.data = append([]byte(nil), data[body:body+eLen]...)
			case recordOverflowData:
				if body+9 > len(data) {
					return pageInfo{}, fmt.Errorf("bdb: overflow record truncated")
				}
				e.pageNum = int(binary.LittleEndian.Uint32(data[body+1 : body+5]))
				e.itemLen = int(binary.LittleEndian.Uint32(data[body+5 : body+9]))
			default:
				return pageInfo{}, fmt.Errorf("bdb: unknown record type %d", rawType)
			}
		default:
			return pageInfo{}, fmt.Errorf("bdb: unexpected page type %d", pgType)
		}
		out.entries = append(out.entries, e)
	}
	return out, nil
}

func extractKVPairs(leaf pageInfo, pages [][]byte) (map[string][]byte, error) {
	out := make(map[string][]byte)
	var lastKey string
	for i, entry := range leaf.entries {
		data, err := entryPayload(entry, pages)
		if err != nil {
			return nil, err
		}
		if i%2 == 0 {
			lastKey = string(data)
			out[lastKey] = nil
		} else {
			out[lastKey] = data
		}
	}
	return out, nil
}

func entryPayload(entry pageEntry, pages [][]byte) ([]byte, error) {
	if entry.recordType == recordKeyData {
		return entry.data, nil
	}
	if entry.recordType != recordOverflowData {
		return nil, fmt.Errorf("bdb: unknown record type %d", entry.recordType)
	}
	var buf []byte
	next := entry.pageNum
	seen := make(map[int]struct{})
	for next != 0 {
		if _, dup := seen[next]; dup {
			return nil, fmt.Errorf("bdb: overflow page cycle")
		}
		seen[next] = struct{}{}
		if int(next) >= len(pages) {
			return nil, fmt.Errorf("bdb: overflow page %d out of range", next)
		}
		op, err := dumpPage(pages[next])
		if err != nil {
			return nil, err
		}
		if op.pgType != overflowData {
			return nil, fmt.Errorf("bdb: bad overflow page")
		}
		buf = append(buf, op.overflow...)
		if entry.itemLen > 0 && len(buf) > entry.itemLen {
			return nil, fmt.Errorf("bdb: overflow record data is larger than stated size")
		}
		next = op.nextPage
	}
	return buf, nil
}

// IsBDBFile reports whether path looks like a Berkeley DB btree wallet file (Core wallet.dat).
func IsBDBFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 16)
	n, _ := f.Read(buf)
	if n < 16 {
		return false
	}
	return binary.LittleEndian.Uint32(buf[12:16]) == btreeMagic
}
