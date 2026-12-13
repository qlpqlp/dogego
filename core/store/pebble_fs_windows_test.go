// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cockroachdb/pebble"
)

func TestPooledReadAtParallelMatchesFile(t *testing.T) {
	// test-only fixture: random bytes, not chain data.
	data := make([]byte, 4<<20)
	rand.New(rand.NewSource(1)).Read(data)
	path := filepath.Join(t.TempDir(), "blob.sst")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := pebbleFS().Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, ok := f.(*pooledReadFile); !ok {
		t.Fatalf("Open returned %T, want pooled reader", f)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			r := rand.New(rand.NewSource(seed))
			buf := make([]byte, 4096)
			for i := 0; i < 500; i++ {
				off := r.Int63n(int64(len(data) - len(buf)))
				n, err := f.ReadAt(buf, off)
				if err != nil || n != len(buf) || !bytes.Equal(buf, data[off:off+int64(len(buf))]) {
					errs <- fmt.Errorf("off %d: n=%d err=%v", off, n, err)
					return
				}
			}
		}(int64(w))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	tail := make([]byte, 100)
	n, err := f.ReadAt(tail, int64(len(data)-40))
	if n != 40 || !errors.Is(err, io.EOF) || !bytes.Equal(tail[:40], data[len(data)-40:]) {
		t.Fatalf("short read at EOF: n=%d err=%v", n, err)
	}
	if n, err := f.ReadAt(tail, int64(len(data)+10)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("read past EOF: n=%d err=%v", n, err)
	}
}

func TestPebbleThroughPooledReadFS(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := pebble.Open(dir, &pebble.Options{FS: pebbleFS(), Logger: noopPebbleLogger{}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2000; i++ {
		if err := db.Set([]byte(fmt.Sprintf("k%05d", i)), []byte(fmt.Sprintf("v%d", i)), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := db.Compact([]byte("k"), []byte("l"), true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2000; i += 37 {
		v, closer, err := db.Get([]byte(fmt.Sprintf("k%05d", i)))
		if err != nil {
			t.Fatal(err)
		}
		if string(v) != fmt.Sprintf("v%d", i) {
			t.Fatalf("k%05d = %q", i, v)
		}
		closer.Close()
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
