// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"os"
	"path/filepath"
	"strings"
)

// legacyTempPurgeMaxEntries bounds how much of a legacy flat-file index directory one
// purge pass reads. indexes/tx on mainnet holds tens of millions of entries; a full
// ReadDir took longer than the 15-minute recovery sweep that called it.
const legacyTempPurgeMaxEntries = 65536

// PurgeStaleTxIndexTemps removes incomplete *.tmp files left by the legacy per-txid writer
// under indexes/tx/ (bounded directory read; entries now live in the index database).
func (x *TxIndex) PurgeStaleTxIndexTemps() (int, error) {
	if x == nil {
		return 0, nil
	}
	return purgeTempFilesBounded(x.RootDir(), ".tmp", legacyTempPurgeMaxEntries)
}

// purgeTempFilesBounded removes files whose name contains suffix (".tmp" also matches
// ".tmp.<pid>.<ns>") among the first maxEntries directory entries.
func purgeTempFilesBounded(dir, suffix string, maxEntries int) (int, error) {
	f, err := os.Open(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()
	removed := 0
	seen := 0
	for seen < maxEntries {
		entries, err := f.ReadDir(1024)
		for _, e := range entries {
			seen++
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.Contains(name, suffix) {
				continue
			}
			if rmErr := os.Remove(filepath.Join(dir, name)); rmErr != nil && !os.IsNotExist(rmErr) {
				return removed, rmErr
			}
			removed++
		}
		if err != nil || len(entries) == 0 {
			break
		}
	}
	return removed, nil
}
