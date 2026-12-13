// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

// KeepExistingHistory records that this wallet was opened by a build that
// leaves stored history and owned coins in place. An older scan could label
// rows with the wrong height. Those rows stay. Starting a new version must
// not delete them, roll the scan cursor back, or empty the owned-coin index.
func (w *Disk) KeepExistingHistory() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.historyScanVerified {
		return nil
	}
	w.historyScanVerified = true
	return w.saveLocked()
}
