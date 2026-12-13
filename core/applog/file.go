// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package applog

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// FileSink appends timestamped lines to debug.log (Core-style).
// Writes are queued to a single goroutine so P2P/IBD threads never block on disk Stat/Write.
type FileSink struct {
	mu     sync.Mutex
	path   string
	f      *os.File
	maxB   int64 // rotate when exceeded; 0 = 100 MiB default
	written int64

	ch     chan string
	flush  chan chan struct{}
	closed atomic.Bool
	// sendMu orders Write's channel send against Close's close(ch).
	sendMu   sync.RWMutex
	chClosed bool
	wg       sync.WaitGroup
	dropped atomic.Uint64
}

const defaultDebugLogMaxBytes = 100 << 20 // 100 MiB like Core shrinkdebugfile ballpark
const fileSinkQueueCap = 8192

// OpenFileSink creates or appends path. Empty path returns nil.
func OpenFileSink(path string) (*FileSink, error) {
	path = filepath.Clean(stringsTrim(path))
	if path == "" || path == "." {
		return nil, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	var written int64
	if st, err := f.Stat(); err == nil {
		written = st.Size()
	}
	s := &FileSink{
		path:    path,
		f:       f,
		maxB:    defaultDebugLogMaxBytes,
		written: written,
		ch:      make(chan string, fileSinkQueueCap),
		flush:   make(chan chan struct{}, 8),
	}
	s.wg.Add(1)
	go s.writerLoop()
	return s, nil
}

func stringsTrim(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}

// Path returns the absolute log file path.
func (s *FileSink) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Dropped returns how many lines were discarded when the async queue was full.
func (s *FileSink) Dropped() uint64 {
	if s == nil {
		return 0
	}
	return s.dropped.Load()
}

// Write appends one line (non-blocking enqueue; drops under backpressure).
func (s *FileSink) Write(level Level, category, message string) {
	if s == nil || s.closed.Load() {
		return
	}
	now := time.Now().Format("2006-01-02T15:04:05.000000")
	line := fmt.Sprintf("%s [%s] [%s] %s\n", now, level.String(), category, message)
	s.sendMu.RLock()
	defer s.sendMu.RUnlock()
	if s.chClosed {
		return
	}
	select {
	case s.ch <- line:
	default:
		s.dropped.Add(1)
	}
}

func (s *FileSink) writerLoop() {
	defer s.wg.Done()
	for {
		select {
		case line, ok := <-s.ch:
			if !ok {
				return
			}
			s.mu.Lock()
			if s.f != nil {
				n, _ := s.f.WriteString(line)
				s.written += int64(n)
				_ = s.maybeRotateLocked()
			}
			s.mu.Unlock()
		case done := <-s.flush:
			// Drain pending lines before acknowledging Sync.
			for {
				select {
				case line := <-s.ch:
					s.mu.Lock()
					if s.f != nil {
						n, _ := s.f.WriteString(line)
						s.written += int64(n)
						_ = s.maybeRotateLocked()
					}
					s.mu.Unlock()
				default:
					goto flushed
				}
			}
		flushed:
			s.mu.Lock()
			if s.f != nil {
				_ = s.f.Sync()
			}
			s.mu.Unlock()
			if done != nil {
				close(done)
			}
		}
	}
}

// Sync waits until queued lines are on disk (tests / clean shutdown).
func (s *FileSink) Sync() {
	if s == nil || s.closed.Load() {
		return
	}
	done := make(chan struct{})
	select {
	case s.flush <- done:
		<-done
	case <-time.After(2 * time.Second):
	}
}

func (s *FileSink) maybeRotateLocked() error {
	if s.maxB <= 0 {
		s.maxB = defaultDebugLogMaxBytes
	}
	if s.written < s.maxB {
		return nil
	}
	_ = s.f.Close()
	bak := s.path + ".1"
	_ = os.Remove(bak)
	_ = os.Rename(s.path, bak)
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		s.f = nil
		return err
	}
	s.f = f
	s.written = 0
	return nil
}

// Close flushes and closes the file.
func (s *FileSink) Close() error {
	if s == nil {
		return nil
	}
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	done := make(chan struct{})
	select {
	case s.flush <- done:
		<-done
	case <-time.After(2 * time.Second):
	}
	s.sendMu.Lock()
	s.chClosed = true
	close(s.ch)
	s.sendMu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f = nil
	return err
}
