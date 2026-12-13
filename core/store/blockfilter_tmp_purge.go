// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

// PurgeStaleBlockFilterTemps removes incomplete *.dat.tmp files left by the legacy
// per-block filter writer under filters/basic/ (bounded directory read).
func (f *BlockFilterIndex) PurgeStaleBlockFilterTemps() (int, error) {
	if f == nil {
		return 0, nil
	}
	return purgeTempFilesBounded(f.Dir(), ".dat.tmp", legacyTempPurgeMaxEntries)
}
