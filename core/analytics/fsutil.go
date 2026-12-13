// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package analytics

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DirSizeBytes sums file sizes under root (directories only traversed).
func DirSizeBytes(root string) (int64, error) {
	root = filepath.Clean(root)
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// ChainStoreBytes returns best-effort on-disk sizes for DogeGo chain data components.
// total is the sum of the reported components (not a full datadir walk of wallet/analytics DBs).
func ChainStoreBytes(chainRoot string) (headers, rawblocks, txindex, total int64) {
	headers, txindex, utxo := chainComponentBytes(chainRoot)
	rawblocks, _ = DirSizeBytes(filepath.Join(filepath.Clean(chainRoot), "rawblocks"))
	total = headers + rawblocks + txindex + utxo
	return headers, rawblocks, txindex, total
}

// ChainHeaderIndexBytes returns headers + txindex + utxo without walking rawblocks/.
func ChainHeaderIndexBytes(chainRoot string) (headers, txindex, utxo int64) {
	return chainComponentBytes(chainRoot)
}

func chainComponentBytes(chainRoot string) (headers, txindex, utxo int64) {
	chainRoot = filepath.Clean(chainRoot)
	headers = dirSizeCached(filepath.Join(chainRoot, "headers"), 5*time.Minute)
	headers += fileSizeIfExists(filepath.Join(chainRoot, "headers.bin"))
	headers += fileSizeIfExists(filepath.Join(chainRoot, "headers_aux.bin"))
	// Tx, address and block-filter indexes live in one Pebble database (indexes/db).
	// The legacy one-file-per-tx tree under indexes/tx is left in place as a
	// read-only fallback and is never walked: on mainnet it holds tens of millions
	// of entries and a single enumeration took longer than the 30-minute cache window.
	txindex = txIndexBytesCached(filepath.Join(chainRoot, "indexes", "db"))
	utxo = fileSizeIfExists(filepath.Join(chainRoot, "utxo.cache"))
	return headers, txindex, utxo
}

// txIndexBytesCached sizes the index database at most twice an hour so the
// analytics tick (every few seconds) never competes with connect for the disk.
var txIndexBytesCache struct {
	sync.Mutex
	path string
	at   time.Time
	n    int64
}

func txIndexBytesCached(path string) int64 {
	txIndexBytesCache.Lock()
	if txIndexBytesCache.path == path && time.Since(txIndexBytesCache.at) < 30*time.Minute {
		n := txIndexBytesCache.n
		txIndexBytesCache.Unlock()
		return n
	}
	txIndexBytesCache.Unlock()
	n, _ := DirSizeBytes(path)
	txIndexBytesCache.Lock()
	txIndexBytesCache.path = path
	txIndexBytesCache.at = time.Now()
	txIndexBytesCache.n = n
	txIndexBytesCache.Unlock()
	return n
}

// dirSizeCached sizes a directory tree at most once per ttl. The headers tree
// walk on every analytics tick held about a third of a core on the NUCBOX.
var dirSizeCache = struct {
	sync.Mutex
	m map[string]dirSizeEntry
}{m: make(map[string]dirSizeEntry)}

type dirSizeEntry struct {
	at time.Time
	n  int64
}

func dirSizeCached(path string, ttl time.Duration) int64 {
	dirSizeCache.Lock()
	if e, ok := dirSizeCache.m[path]; ok && time.Since(e.at) < ttl {
		dirSizeCache.Unlock()
		return e.n
	}
	dirSizeCache.Unlock()
	n := SubdirSizeIfExists(path)
	dirSizeCache.Lock()
	dirSizeCache.m[path] = dirSizeEntry{at: time.Now(), n: n}
	dirSizeCache.Unlock()
	return n
}

func fileSizeIfExists(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// SubdirSizeIfExists returns DirSizeBytes when path exists.
func SubdirSizeIfExists(path string) int64 {
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		if st != nil && !st.IsDir() {
			return st.Size()
		}
		return 0
	}
	n, _ := DirSizeBytes(path)
	return n
}

// IsIgnoredWalkError skips optional missing paths during walks.
func IsIgnoredWalkError(err error) bool {
	return err != nil && (os.IsNotExist(err) || strings.Contains(err.Error(), "not exist"))
}
