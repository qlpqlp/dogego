// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package bdb

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestIsBDBFileMetaMagic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.dat")
	page := make([]byte, 512)
	binary.LittleEndian.PutUint32(page[12:16], btreeMagic)
	binary.LittleEndian.PutUint32(page[20:24], 512)
	page[28] = btreeMeta
	if err := os.WriteFile(path, page, 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsBDBFile(path) {
		t.Fatal("expected bdb file")
	}
}

func TestOpenKVRejectsTruncated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.dat")
	if err := os.WriteFile(path, []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenKV(path); err == nil {
		t.Fatal("expected error")
	}
}

func TestOpenKVInternalAndOverflow(t *testing.T) {
	const pageSize = 512
	pages := make([][]byte, 5)
	for i := range pages {
		pages[i] = make([]byte, pageSize)
	}
	writeMetaPage(pages[0], 0, 1, 4)
	mainRef := make([]byte, 4)
	binary.BigEndian.PutUint32(mainRef, 2)
	pages[1] = writeLeafPage(1, [][2][]byte{{[]byte(subDBName), mainRef}})
	writeMetaPage(pages[2], 2, 3, 4)
	pages[3] = writeInternalPage(3, 4)
	payload := []byte("overflow-value")
	pages[4] = writeLeafPage(4, [][2][]byte{{[]byte("k"), []byte("v")}})
	// Second file: overflow value on its own leaf, covered below.
	var file []byte
	for _, p := range pages {
		file = append(file, p...)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.dat")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := OpenKV(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got["k"]) != "v" {
		t.Fatalf("internal leaf: got %q", got["k"])
	}

	ovPages := make([][]byte, 5)
	for i := range ovPages {
		ovPages[i] = make([]byte, pageSize)
	}
	writeMetaPage(ovPages[0], 0, 1, 4)
	ovPages[1] = writeLeafPage(1, [][2][]byte{{[]byte(subDBName), mainRef}})
	writeMetaPage(ovPages[2], 2, 3, 4)
	ovPages[3] = writeLeafOverflow(3, "big", 4, payload)
	ovPages[4] = writeOverflowPage(4, payload)
	var ovFile []byte
	for _, p := range ovPages {
		ovFile = append(ovFile, p...)
	}
	ovPath := filepath.Join(dir, "overflow.dat")
	if err := os.WriteFile(ovPath, ovFile, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = OpenKV(ovPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got["big"]) != string(payload) {
		t.Fatalf("overflow: got %q", got["big"])
	}
}
