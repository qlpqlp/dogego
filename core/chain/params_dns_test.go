// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package chain

import "testing"

func TestRebootTestnetDNSSeedsFirst(t *testing.T) {
	p, err := ParamsFor(RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.DNSSeeds) == 0 || p.DNSSeeds[0] != "tseed.dogego.org" {
		t.Fatalf("reboot testnet DNSSeeds[0]=%#v want tseed.dogego.org first", p.DNSSeeds)
	}
	if len(p.DNSSeeds) < 2 || p.DNSSeeds[1] != "tseed.thedogego.org" {
		t.Fatalf("reboot testnet DNSSeeds[1]=%#v want tseed.thedogego.org second", p.DNSSeeds)
	}
	got := WithDNSSeeds(p, []string{"extra.example.org", "TSEED.dogego.org"})
	if len(got.DNSSeeds) != 3 || got.DNSSeeds[0] != "tseed.dogego.org" || got.DNSSeeds[1] != "tseed.thedogego.org" || got.DNSSeeds[2] != "extra.example.org" {
		t.Fatalf("extra seeds should append after the default tseed hosts: %#v", got.DNSSeeds)
	}
	if len(p.FixedPeers) == 0 {
		t.Fatal("fixed Core pnSeed6_test peers should remain")
	}
}

func TestWithDNSSeedsDedupes(t *testing.T) {
	p, _ := ParamsFor(RebootTestnet)
	p.DNSSeeds = []string{"seed.example.com"}
	got := WithDNSSeeds(p, []string{"SEED.example.com", "other.org", ""})
	if len(got.DNSSeeds) != 2 {
		t.Fatalf("seeds %#v", got.DNSSeeds)
	}
	if got.DNSSeeds[0] != "seed.example.com" || got.DNSSeeds[1] != "other.org" {
		t.Fatalf("order %#v", got.DNSSeeds)
	}
}

func TestWithoutDNSSeeds(t *testing.T) {
	p, _ := ParamsFor(MainnetDogecoin)
	if len(p.DNSSeeds) == 0 {
		t.Fatal("mainnet should have DNS seeds")
	}
	got := WithoutDNSSeeds(p)
	if len(got.DNSSeeds) != 0 {
		t.Fatalf("DNSSeeds %#v", got.DNSSeeds)
	}
	if len(got.FixedPeers) == 0 {
		t.Fatal("fixed peers should remain")
	}
}

func TestMainnetDNSSeedsIncludeDogecoinOrg(t *testing.T) {
	p, err := ParamsFor(MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.DNSSeeds) == 0 || p.DNSSeeds[0] != "seed.dogego.org" {
		t.Fatalf("mainnet DNSSeeds[0]=%#v want seed.dogego.org first", p.DNSSeeds)
	}
	if len(p.DNSSeeds) < 2 || p.DNSSeeds[1] != "seed.thedogego.org" {
		t.Fatalf("mainnet DNSSeeds[1]=%#v want seed.thedogego.org second", p.DNSSeeds)
	}
	want := map[string]bool{"seed.dogego.org": true, "seed.thedogego.org": true, "seed.multidoge.org": true, "seed2.multidoge.org": true, "seed.dogecoin.org": true}
	for _, s := range p.DNSSeeds {
		delete(want, s)
	}
	if len(want) != 0 {
		t.Fatalf("missing DNS seeds %#v; have %#v", want, p.DNSSeeds)
	}
}
