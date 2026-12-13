// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"encoding/hex"

	"dogego/chain"
	"dogego/mempool"
	"dogego/wire"
)

// HDPublicScriptsReady reports whether the wallet can match coins without the
// spend seed. Unlock is only required to sign. A locked wallet still scans the
// primary address and any change scripts already saved.
func (w *Disk) HDPublicScriptsReady() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hdEnabled() || len(w.hdPubScripts) > 0 || len(w.p2pkhScriptLocked()) > 0 {
		return true
	}
	return false
}

// AdoptOwnChangeScripts records change scriptPubKeys from transactions this
// wallet created. The scripts are public, so a locked wallet can see the
// change without the spend seed. Returns how many new scripts were saved.
func (w *Disk) AdoptOwnChangeScripts(pkhVer, shVer byte) int {
	if w == nil {
		return 0
	}
	hexes := w.ListRememberedTxHex()
	if len(hexes) == 0 {
		return 0
	}
	payByTx := make(map[string]int64)
	destByTx := make(map[string]string)
	for _, r := range w.ListScannedTx() {
		if r.Category != "send" || r.TxID == "" {
			continue
		}
		if r.AmountKoinu < 0 && -r.AmountKoinu > payByTx[r.TxID] {
			payByTx[r.TxID] = -r.AmountKoinu
		}
		if r.Address != "" {
			destByTx[r.TxID] = r.Address
		}
	}
	own := w.Address()
	tracked := make(map[string]struct{})
	for _, s := range w.SpendScripts() {
		if len(s) > 0 {
			tracked[string(s)] = struct{}{}
		}
	}
	var extra [][]byte
	for txid, hx := range hexes {
		raw, err := hex.DecodeString(hx)
		if err != nil || len(raw) == 0 {
			continue
		}
		tx, err := wire.DeserializeTx(raw)
		if err != nil || tx == nil {
			continue
		}
		id := mempool.TxIDDisplayHex(tx.TxHash())
		pay := payByTx[id]
		if pay == 0 {
			pay = payByTx[txid]
		}
		dest := destByTx[id]
		if dest == "" {
			dest = destByTx[txid]
		}
		// No send row means the payment and the change cannot be told apart.
		if dest == "" && pay == 0 {
			continue
		}
		var candidates [][]byte
		var externalSum int64
		for _, out := range tx.Vout {
			if out.Value <= 0 || len(out.PkScript) == 0 {
				continue
			}
			if _, ok := tracked[string(out.PkScript)]; ok {
				continue
			}
			addr := chain.ScriptPubKeyAddress(out.PkScript, pkhVer, shVer)
			if addr == "" {
				continue
			}
			externalSum += out.Value
			if dest != "" && addr == dest {
				continue
			}
			if pay > 0 && out.Value == pay {
				continue
			}
			candidates = append(candidates, append([]byte(nil), out.PkScript...))
		}
		// The recorded send amount is every output that was not recognized as
		// ours. Without a destination address that sum cannot separate the
		// payment from the change.
		if dest == "" && pay > 0 && externalSum == pay {
			continue
		}
		if dest != "" && dest == own && pay > 0 && externalSum == pay {
			continue
		}
		for _, pk := range candidates {
			if _, ok := tracked[string(pk)]; ok {
				continue
			}
			extra = append(extra, pk)
			tracked[string(pk)] = struct{}{}
		}
	}
	if len(extra) == 0 {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hdPubScripts = append(w.hdPubScripts, extra...)
	w.hdScriptsScanned = false
	if err := w.saveLocked(); err != nil {
		return 0
	}
	return len(extra)
}

// PrepareRescanScripts makes change scripts visible before a user rescan.
// Unlock is not required. When the seed is loaded, the public scripts are
// saved so a later locked scan still sees the same coins.
func (w *Disk) PrepareRescanScripts(pkhVer, shVer byte) int {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	if w.hdEnabled() {
		w.refreshHDPubScriptsLocked()
		_ = w.saveLocked()
	}
	w.mu.Unlock()
	return w.AdoptOwnChangeScripts(pkhVer, shVer)
}

// HDScriptsScanned reports whether history has been rescanned since the public
// HD scripts last changed.
func (w *Disk) HDScriptsScanned() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hdScriptsScanned
}

// MarkHDScriptsScanned records that a rescan with the current public scripts
// has been started (the cursor rewind is already on disk).
func (w *Disk) MarkHDScriptsScanned() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hdScriptsScanned {
		return nil
	}
	w.hdScriptsScanned = true
	w.historyRescanSet = false
	return w.saveLocked()
}

// RequestHistoryRescan asks the catch-up loop to walk stored blocks again from
// height. A later, lower height replaces a higher one. No-op once the rescan
// has been marked.
func (w *Disk) RequestHistoryRescan(from int64) {
	if w == nil || from < 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hdScriptsScanned {
		return
	}
	if !w.historyRescanSet || from < w.historyRescanFrom {
		w.historyRescanFrom = from
		w.historyRescanSet = true
	}
}

// TakeHistoryRescan returns a queued rewind height when the cursor is already
// at or past it. The request stays queued while the cursor is still behind.
func (w *Disk) TakeHistoryRescan(cursor int64) (int64, bool) {
	if w == nil {
		return 0, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.historyRescanSet || cursor < w.historyRescanFrom {
		return 0, false
	}
	h := w.historyRescanFrom
	w.historyRescanSet = false
	return h, true
}
