// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

//go:build windows

package store

import (
	"errors"
	"io"
	"sync"
	"time"

	"github.com/cockroachdb/pebble/vfs"
	"golang.org/x/sys/windows"
)

// pebbleFS gives each concurrent sstable reader its own synchronous handle.
// os.File.ReadAt on Windows takes an exclusive per-file lock and seeks, and the
// kernel serializes I/O per synchronous handle, so the parallel UTXO prefetch ran
// at queue depth 1 per sstable. Overlapped handles are not the answer: buffered
// async reads that miss the file cache are queued to a few system worker threads
// (measured live: p50 10 ms vs 0.56 ms for the locked path).
func pebbleFS() vfs.FS { return pooledReadFS{FS: vfs.Default} }

type pooledReadFS struct{ vfs.FS }

func (fs pooledReadFS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	f, err := fs.FS.Open(name, opts...)
	if err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return f, nil
	}
	return &pooledReadFile{File: f, name: p}, nil
}

// pooledReadMaxIdle bounds idle handles kept per open sstable.
const pooledReadMaxIdle = 8

type pooledReadFile struct {
	vfs.File
	name   *uint16
	mu     sync.Mutex
	idle   []windows.Handle
	closed bool
}

func (f *pooledReadFile) getHandle() (windows.Handle, bool) {
	f.mu.Lock()
	if n := len(f.idle); n > 0 {
		h := f.idle[n-1]
		f.idle = f.idle[:n-1]
		f.mu.Unlock()
		return h, true
	}
	closed := f.closed
	f.mu.Unlock()
	if closed {
		return 0, false
	}
	h, err := windows.CreateFile(f.name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return 0, false
	}
	return h, true
}

func (f *pooledReadFile) putHandle(h windows.Handle) {
	f.mu.Lock()
	if !f.closed && len(f.idle) < pooledReadMaxIdle {
		f.idle = append(f.idle, h)
		f.mu.Unlock()
		return
	}
	f.mu.Unlock()
	_ = windows.CloseHandle(h)
}

var errNegativeReadOffset = errors.New("store: negative read offset")

func (f *pooledReadFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errNegativeReadOffset
	}
	h, ok := f.getHandle()
	if !ok {
		return f.File.ReadAt(p, off)
	}
	defer f.putHandle(h)
	t0 := time.Now()
	total := 0
	defer func() {
		utxoReadStats.fileReads.Add(1)
		utxoReadStats.fileBytes.Add(int64(total))
		utxoReadStats.fileNanos.Add(int64(time.Since(t0)))
	}()
	for total < len(p) {
		chunk := p[total:]
		if len(chunk) > 1<<30 {
			chunk = chunk[:1<<30]
		}
		pos := off + int64(total)
		// On a synchronous handle the OVERLAPPED block only carries the offset;
		// ReadFile returns when the read is done, so no Seek and no shared cursor.
		ov := windows.Overlapped{Offset: uint32(pos), OffsetHigh: uint32(pos >> 32)}
		var n uint32
		err := windows.ReadFile(h, chunk, &n, &ov)
		total += int(n)
		if err == windows.ERROR_HANDLE_EOF || (err == nil && n == 0) {
			return total, io.EOF
		}
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (f *pooledReadFile) Close() error {
	f.mu.Lock()
	f.closed = true
	idle := f.idle
	f.idle = nil
	f.mu.Unlock()
	for _, h := range idle {
		_ = windows.CloseHandle(h)
	}
	return f.File.Close()
}
