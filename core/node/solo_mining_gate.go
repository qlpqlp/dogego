// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import "dogego/rpc"

const (
	soloMiningWaitBodies  = "waiting for the full blockchain download to reach the header tip"
	soloMiningWaitConnect = "waiting for chain verification to reach the tip"
	soloMiningWaitHeaders = "waiting for headers to catch the network tip"
	soloMiningWaitIBD     = "waiting until initial block download finishes (node at the network tip)"
	soloMiningWaitGeneric = "waiting until the blockchain is downloaded and at the network tip"
	// soloMiningTipSlack is how far bodies or chainActive may trail the header tip
	// while hashing still runs. Core's getblocktemplate keeps producing work on the
	// connected chain through a short tip race. The transaction index is not an input.
	soloMiningTipSlack int64 = 6
)

// SoloMiningTipReady reports whether in-process solo mining may hash.
// Hashing stays off during a deep body or connect gap and during Core-shaped IBD.
// A few blocks of tip lag does not stop it, and the transaction index is ignored.
// Reboot-testnet founder (no network chain yet) may mine a complete local chain.
func SoloMiningTipReady(o SoloMinerOpts) (ready bool, reason string) {
	founder := o.FounderSolo != nil && o.FounderSolo()
	catchUp := o.HeaderCatchUp != nil && o.HeaderCatchUp()

	tip, cont, chainActive := int64(-1), int64(-1), int64(-1)
	if o.BlockStore != nil && o.BlockStore.Journal != nil {
		if h, err := o.BlockStore.Journal.TipHeight(); err == nil {
			tip = h
		}
		cont = o.BlockStore.ContiguousRawHeight()
		if o.BlockStore.Utxo != nil {
			chainActive = o.BlockStore.Utxo.TipHeight()
		}
		if chainActive < 0 {
			chainActive = cont
		}
	}
	bodyNear := tip >= 0 && cont >= 0 && tip-cont <= soloMiningTipSlack
	// chainActive at the header tip is enough to hash. A contiguous cursor
	// behind that chain is a body index, not an unvalidated tip. Core's
	// getblocktemplate keeps producing work on the connected chain.
	chainNear := tip >= 0 && chainActive >= 0 && tip-chainActive <= soloMiningTipSlack
	nearTip := chainNear || bodyNear

	if o.BlockStore != nil && BodiesBehindHeaders(o.BlockStore) && !chainNear && !nearTip {
		return false, soloMiningWaitBodies
	}
	if tip >= 0 && chainActive >= 0 && tip-chainActive > soloMiningTipSlack {
		return false, soloMiningWaitConnect
	}
	if catchUp && !founder && !nearTip {
		return false, soloMiningWaitHeaders
	}

	if o.Journal != nil && !founder && !nearTip {
		snap := rpc.ComputeChainIBDSnapshot(o.Journal, o.ChainName, o.Raw, o.Paths)
		if snap.IBD {
			return false, soloMiningWaitIBD
		}
	}
	return true, ""
}
