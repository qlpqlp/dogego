// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "dogego/config"

// effectiveProcessRAMMB is the Go heap ceiling for this process.
// An explicit process_ram_mb is honoured (then clamped to the host budget).
// When it is unset and instances.json lists two or more peers, the solo auto
// ceiling is split so mainnet and testnet share one host budget.
func effectiveProcessRAMMB(configured int, dataDir string) (mb int, explicit bool, peers int) {
	total := systemTotalMemoryMB()
	explicit = configured > 0
	peers = 1
	if inst, err := config.LoadInstances(dataDir); err == nil {
		if n := len(inst.Instances); n >= 2 {
			peers = n
		}
	}
	if explicit || peers < 2 {
		return config.EffectiveProcessRAMMBWithTotal(configured, total), explicit, peers
	}
	return config.AutoProcessRAMMBShared(total, peers), false, peers
}
