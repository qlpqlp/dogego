// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AtomicWriteFile writes path atomically (tmp + rename), falling back to in-place
// overwrite when rename fails (Windows: dest or .tmp briefly open by dashboard/antivirus).
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicWriteFile(path, data, perm)
}

// atomicWriteFile writes path atomically (tmp + rename), falling back to in-place
// overwrite when rename fails (Windows: manifest.json open for read by dashboard).
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicWriteFileStall(path, data, perm, 0)
}

// atomicWriteFileStall is atomicWriteFile with an optional sleep after the .tmp write (crash tests).
func atomicWriteFileStall(path string, data []byte, perm os.FileMode, stallAfterTmp time.Duration) error {
	// One writer per path in this process. Concurrent writers made Windows
	// rename-over fail and reach the remove+rename / in-place fallbacks below,
	// where two of them interleaved into torn JSON or a briefly missing file.
	mu := atomicWritePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*25) * time.Millisecond)
		}
		// Unique .tmp so concurrent writers cannot steal a shared path+".tmp" between
		// WriteFile and Rename on Windows. Crash tests (stallAfterTmp>0) keep path+".tmp".
		tmp := path + ".tmp"
		if stallAfterTmp == 0 {
			tmp = fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), time.Now().UnixNano()+int64(attempt))
		}
		if err := os.WriteFile(tmp, data, perm); err != nil {
			lastErr = err
			if !isReplaceExistingErr(err) {
				return err
			}
			continue
		}
		if stallAfterTmp > 0 {
			time.Sleep(stallAfterTmp)
		}
		if err := os.Rename(tmp, path); err == nil {
			return nil
		} else if os.IsNotExist(err) || isMissingFileErr(err) {
			// Another writer already renamed/removed this tmp - retry with a fresh name.
			lastErr = err
			continue
		} else if !isReplaceExistingErr(err) {
			_ = os.Remove(tmp)
			return err
		} else {
			lastErr = err
		}
		// Windows: destination exists or is briefly open (dashboard Lookup / antivirus).
		// Prefer remove+rename; fall back to in-place overwrite.
		_ = os.Remove(path)
		if err := os.Rename(tmp, path); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if err := os.WriteFile(path, data, perm); err == nil {
			_ = os.Remove(tmp)
			return nil
		} else {
			lastErr = err
			_ = os.Remove(tmp)
			if !isReplaceExistingErr(err) && !isMissingFileErr(err) {
				return err
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("atomic write failed")
	}
	return lastErr
}

var atomicWriteLocks sync.Map // cleaned path -> *sync.Mutex

func atomicWritePathLock(path string) *sync.Mutex {
	key := filepath.Clean(path)
	if v, ok := atomicWriteLocks.Load(key); ok {
		return v.(*sync.Mutex)
	}
	v, _ := atomicWriteLocks.LoadOrStore(key, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func isReplaceExistingErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrExist) {
		return true
	}
	// Windows ERROR_ALREADY_EXISTS / sharing violation on Rename over open file.
	msg := err.Error()
	return containsAny(msg, "Access is denied", "being used by another process", "cannot replace", "already exists")
}

func isMissingFileErr(err error) bool {
	if err == nil {
		return false
	}
	if os.IsNotExist(err) {
		return true
	}
	return containsAny(err.Error(), "The system cannot find the file specified", "no such file or directory")
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && len(s) >= len(sub) {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}
