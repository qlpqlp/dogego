// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import "dogego/chain"

// ProtocolChange is one height-triggered Dogecoin consensus change.
// Height < 0 means the deployment exists in parameters but has no activation height.
type ProtocolChange struct {
	ID      string `json:"id"`
	Height  int64  `json:"height"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

// DigishieldActivationHeight is the first mainnet block that uses per-block Digishield retargets.
// Reboot testnet enables Digishield from height 1 (height 0 stays on the launch window).
func DigishieldActivationHeight(net chain.Network) int64 {
	switch net {
	case chain.MainnetDogecoin:
		return 145000
	case chain.RebootTestnet:
		return 1
	default:
		return 0
	}
}

// ProtocolChanges lists Dogecoin consensus changes in height order.
// Heights come from the same parameters ConnectBlock uses.
func ProtocolChanges(net chain.Network) []ProtocolChange {
	switch net {
	case chain.MainnetDogecoin, chain.RebootTestnet:
	default:
		return nil
	}
	dc := LookupConsensus(net, 1<<30)
	aux := AuxpowActivationHeight(net)
	digi := DigishieldActivationHeight(net)
	tail := tailSubsidyHeight(net)
	out := []ProtocolChange{
		{
			ID: "launch", Height: 0, Kind: "launch", Name: "Launch rules",
			Summary: "Original rules. Difficulty retargets on a 4 hour window, the block subsidy is a random amount, and a coinbase can be spent after 30 blocks.",
		},
	}
	if net == chain.RebootTestnet {
		out[0].Summary = "Genesis block on reboot testnet. Digishield, the 10,000 DOGE tail subsidy, and 240-block coinbase maturity start at the next block."
	}
	out = append(out, ProtocolChange{
		ID: "digishield", Height: digi, Kind: "hard", Name: "Digishield",
		Summary: "Hard fork. Difficulty retargets every block instead of every 4 hours. The random subsidy ends and the fixed halving schedule starts. Coinbases created from this height mature after 240 blocks.",
	})
	if net == chain.RebootTestnet {
		out[len(out)-1].Summary = "Hard fork from block 1. Digishield retargets, a flat 10,000 DOGE subsidy, and 240-block coinbase maturity."
	}
	out = append(out, ProtocolChange{
		ID: "auxpow", Height: aux, Kind: "hard", Name: "AuxPoW",
		Summary: "Hard fork. Blocks must include a merge-mining proof (AuxPoW). A legacy scrypt-only header is rejected from this height on.",
	})
	out = append(out, ProtocolChange{
		ID: "csv", Height: int64(dc.CSVHeight), Kind: "soft", Name: "CSV",
		Summary: "Soft fork. BIP68 relative locktime, BIP112 CHECKSEQUENCEVERIFY, and BIP113 median time past. This node enforces them from this height.",
	})
	if net == chain.MainnetDogecoin {
		out = append(out, ProtocolChange{
			ID: "tail_subsidy", Height: tail, Kind: "rule", Name: "Tail subsidy",
			Summary: "Scheduled rule from the Digishield subsidy schedule. After six 100,000-block halvings the block subsidy stays at 10,000 DOGE.",
		})
	}
	out = append(out, ProtocolChange{
		ID: "bip34_bip66", Height: int64(dc.BIP34Height), Kind: "soft", Name: "BIP34 and BIP66",
		Summary: "Soft forks at the same height. BIP34 puts the block height in the coinbase. BIP66 requires strict DER signatures.",
	})
	if dc.BIP66Height != dc.BIP34Height {
		out[len(out)-1].Summary = "Soft fork. BIP34 puts the block height in the coinbase."
		out = append(out, ProtocolChange{
			ID: "bip66", Height: int64(dc.BIP66Height), Kind: "soft", Name: "BIP66",
			Summary: "Soft fork. Signatures must be strict DER.",
		})
	}
	out = append(out, ProtocolChange{
		ID: "bip65", Height: int64(dc.BIP65Height), Kind: "soft", Name: "BIP65",
		Summary: "Soft fork. OP_CHECKLOCKTIMEVERIFY. A transaction output can require that it stay unspent until a lock time.",
	})
	for _, dep := range BIP9ParamsForNetwork(net).Deployments {
		if dep.Name == "segwit" && dep.Timeout == 0 {
			out = append(out, ProtocolChange{
				ID: "segwit", Height: -1, Kind: "soft", Name: "Segwit",
				Summary: "Present in the BIP9 parameter list with no timeout, so it never activates. Dogecoin blocks do not use witness data.",
			})
		}
	}
	return out
}

func tailSubsidyHeight(net chain.Network) int64 {
	sp := LookupSubsidyParams(net, AuxpowActivationHeight(net))
	if sp.TailRewardFromHeight1 {
		return 1
	}
	if sp.HalvingInterval <= 0 {
		return 0
	}
	return 6 * sp.HalvingInterval
}
