// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package consensus

import (
	"testing"

	"dogego/chain"
)

func TestProtocolChangesMainnetMatchesConsensus(t *testing.T) {
	rows := ProtocolChanges(chain.MainnetDogecoin)
	byID := map[string]ProtocolChange{}
	var prev int64 = -2
	for _, row := range rows {
		byID[row.ID] = row
		if row.Height >= 0 && row.Height < prev {
			t.Fatalf("%s height %d out of order after %d", row.ID, row.Height, prev)
		}
		if row.Height >= 0 {
			prev = row.Height
		}
	}
	digi := DigishieldActivationHeight(chain.MainnetDogecoin)
	if byID["digishield"].Height != digi || digi != 145000 {
		t.Fatalf("digishield height %d", byID["digishield"].Height)
	}
	before := LookupConsensus(chain.MainnetDogecoin, digi-1)
	after := LookupConsensus(chain.MainnetDogecoin, digi)
	if before.Digishield || !after.Digishield {
		t.Fatal("Digishield flag must flip at the catalog height")
	}
	if before.CoinbaseMaturity != 30 || after.CoinbaseMaturity != 240 {
		t.Fatalf("maturity %d -> %d", before.CoinbaseMaturity, after.CoinbaseMaturity)
	}
	aux := AuxpowActivationHeight(chain.MainnetDogecoin)
	if byID["auxpow"].Height != aux || aux != 371337 {
		t.Fatalf("auxpow height %d", byID["auxpow"].Height)
	}
	if LookupConsensus(chain.MainnetDogecoin, aux-1).AllowLegacyBlocks {
		if LookupConsensus(chain.MainnetDogecoin, aux).AllowLegacyBlocks {
			t.Fatal("AuxPoW height must be the first block that rejects legacy headers")
		}
	} else {
		t.Fatal("block before AuxPoW should still allow a legacy header")
	}
	dc := LookupConsensus(chain.MainnetDogecoin, aux)
	if byID["csv"].Height != int64(dc.CSVHeight) || dc.CSVHeight != 419328 {
		t.Fatalf("csv height %d", byID["csv"].Height)
	}
	if byID["bip34_bip66"].Height != int64(dc.BIP34Height) || dc.BIP34Height != 1034383 || dc.BIP66Height != 1034383 {
		t.Fatalf("bip34/66 height %d", byID["bip34_bip66"].Height)
	}
	if byID["bip65"].Height != int64(dc.BIP65Height) || dc.BIP65Height != 3464751 {
		t.Fatalf("bip65 height %d", byID["bip65"].Height)
	}
	if byID["tail_subsidy"].Height != 600000 {
		t.Fatalf("tail height %d", byID["tail_subsidy"].Height)
	}
	if BlockSubsidy(599999, [32]byte{}, chain.MainnetDogecoin) == 10_000*KoinuPerCoin {
		t.Fatal("tail subsidy must not apply before height 600000")
	}
	if got := BlockSubsidy(600000, [32]byte{}, chain.MainnetDogecoin); got != 10_000*KoinuPerCoin {
		t.Fatalf("subsidy at 600000 = %d", got)
	}
	if byID["segwit"].Height != -1 {
		t.Fatal("segwit has no activation height")
	}
}

func TestProtocolChangesRebootTestnet(t *testing.T) {
	rows := ProtocolChanges(chain.RebootTestnet)
	byID := map[string]ProtocolChange{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	if byID["digishield"].Height != 1 {
		t.Fatalf("digishield %d", byID["digishield"].Height)
	}
	if byID["auxpow"].Height != AuxpowActivationHeight(chain.RebootTestnet) {
		t.Fatalf("auxpow %d", byID["auxpow"].Height)
	}
	dc := LookupConsensus(chain.RebootTestnet, 158100)
	if byID["bip34_bip66"].Height != int64(dc.BIP34Height) || byID["csv"].Height != int64(dc.CSVHeight) {
		t.Fatalf("buried heights bip34 %d csv %d", byID["bip34_bip66"].Height, byID["csv"].Height)
	}
	if _, ok := byID["tail_subsidy"]; ok {
		t.Fatal("reboot testnet tail starts at height 1 inside Digishield, not as its own row")
	}
}
