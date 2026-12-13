// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"dogego/applog"
	"dogego/store"
)

// ReindexChainstateRequestName is the one-shot request file under <datadir>/<network>/.
// Creating it asks the next start to rebuild the chainstate (Core -reindex-chainstate)
// without passing a CLI flag, which tray / autostart launches cannot do.
const ReindexChainstateRequestName = "reindex-chainstate"

// reindexChainstatePending is consumed by the first LoadUtxoSnapshotAtStartup call of a
// run, so the deferred open path and the synchronous path wipe at most once.
var reindexChainstatePending atomic.Bool

// ReindexChainstateRequestPath is the request file for chainDir ("" when chainDir is empty).
func ReindexChainstateRequestPath(chainDir string) string {
	if strings.TrimSpace(chainDir) == "" {
		return ""
	}
	return filepath.Join(chainDir, ReindexChainstateRequestName)
}

// RequestReindexChainstate writes the request file so the next start rebuilds the chainstate.
func RequestReindexChainstate(chainDir string) error {
	p := ReindexChainstateRequestPath(chainDir)
	if p == "" {
		return fmt.Errorf("reindex-chainstate: empty chain dir")
	}
	return os.WriteFile(p, []byte("requested\n"), 0o600)
}

// ReindexChainstateRequested reports whether the request file exists under chainDir.
func ReindexChainstateRequested(chainDir string) bool {
	p := ReindexChainstateRequestPath(chainDir)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// armReindexChainstate decides at startup whether this run rebuilds the chainstate.
func armReindexChainstate(flag bool, chainDir string) bool {
	want := flag || ReindexChainstateRequested(chainDir)
	reindexChainstatePending.Store(want)
	return want
}

// wipeChainstateForReindex empties the chainstate so connect catch-up replays every
// stored body from genesis through the normal validated connect path. Stored bodies,
// headers, and indexes are kept. The request file is removed only after the wipe is
// durable; an interrupted replay then resumes from the last flushed height on the next
// start instead of wiping again.
func wipeChainstateForReindex(utxo *store.UtxoCache, chainDir, legacySnapPath string) {
	prevTip := utxo.TipHeight()
	prevCount := utxo.Count()
	utxo.Reset()
	if legacySnapPath != "" {
		if err := store.QuarantineUtxoSnapshot(legacySnapPath, "reindex"); err != nil {
			applog.Line("utxo", "reindex-chainstate: legacy utxo.cache quarantine: "+err.Error())
		}
	}
	for _, p := range []string{
		fundingScanFloorFile(chainDir),
		fundingScanUpFile(chainDir),
		fundingScanDoneFile(chainDir),
	} {
		if p != "" {
			_ = os.Remove(p)
		}
	}
	if p := ReindexChainstateRequestPath(chainDir); p != "" {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			applog.Line("utxo", "reindex-chainstate: remove request file: "+err.Error())
		}
	}
	applog.Line("utxo", fmt.Sprintf("reindex-chainstate: wiped chainstate (was tip %d, %d outputs); replaying stored blocks from genesis", prevTip, prevCount))
}
