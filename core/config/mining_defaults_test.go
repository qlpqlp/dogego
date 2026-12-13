// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package config

import "testing"

func TestEffectiveMine_rebootTestnetDefaultsOn(t *testing.T) {
	m := Merged{Network: "testnet", NodeMode: "full", Mine: false}
	if !EffectiveMine(m, false, false) {
		t.Fatal("expected auto mine on reboot testnet")
	}
}

func TestEffectiveMine_cliMineFalse(t *testing.T) {
	m := Merged{Network: "reboottestnet", NodeMode: "full"}
	if EffectiveMine(m, true, false) {
		t.Fatal("CLI -mine=false should disable")
	}
}

func TestEffectiveMine_mainnetHonorsMineFlag(t *testing.T) {
	m := Merged{Network: "mainnet", NodeMode: "full", Mine: true, MiningAddress: "DSomewhere"}
	if !EffectiveMine(m, false, false) {
		t.Fatal("mainnet mine=true should enable in-process solo")
	}
	m.Mine = false
	if EffectiveMine(m, false, false) {
		t.Fatal("mainnet mine=false should stay off")
	}
}

func TestEffectiveMine_mainnetCLI(t *testing.T) {
	m := Merged{Network: "mainnet", NodeMode: "full", MiningAddress: "DSomewhere"}
	if !EffectiveMine(m, true, true) {
		t.Fatal("CLI -mine=true should enable mainnet solo")
	}
}

func TestApplyTestnetAutoMine_wizard(t *testing.T) {
	f := File{Network: "testnet", NodeMode: "full"}
	ApplyTestnetAutoMine(&f)
	if !f.Mine {
		t.Fatal("wizard seed should enable mine on testnet")
	}
}

func TestPreferGPUMining(t *testing.T) {
	m := Merged{GpuMiner: true, GpuMinerDevice: "gpu"}
	if !PreferGPUMining(m) {
		t.Fatal("expected PreferGPU when gpuminer set")
	}
	m.GpuMinerDevice = "cpu"
	if PreferGPUMining(m) {
		t.Fatal("device=cpu should force off PreferGPU")
	}
	m.GpuMiner = false
	m.GpuMinerDevice = "gpu"
	if PreferGPUMining(m) {
		t.Fatal("gpuminer false should disable PreferGPU")
	}
}
