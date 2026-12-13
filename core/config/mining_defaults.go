// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package config

import "strings"

// IsRebootTestnetNetwork reports testnet / reboot testnet slug (real scrypt PoW; RelaxedPoW=false).
func IsRebootTestnetNetwork(network string) bool {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "testnet", "reboottestnet":
		return true
	default:
		return false
	}
}

// ApplyTestnetAutoMine enables background mining on new reboot testnet installs (wallet payout).
func ApplyTestnetAutoMine(f *File) {
	if f == nil {
		return
	}
	if !IsRebootTestnetNetwork(f.Network) {
		return
	}
	if strings.ToLower(strings.TrimSpace(f.NodeMode)) == "spv" || f.NoWallet {
		return
	}
	f.Mine = true
}

// EffectiveMine resolves whether the in-process solo miner runs this process.
// Reboot testnet defaults to on unless -mine was set on the CLI.
// Mainnet honors config/CLI mine (opt-in; not auto-enabled).
func EffectiveMine(m Merged, cliMineVisited bool, cliMine bool) bool {
	if strings.ToLower(strings.TrimSpace(m.NodeMode)) == "spv" {
		return false
	}
	if m.NoWallet && strings.TrimSpace(m.MiningAddress) == "" {
		return false
	}
	if cliMineVisited {
		return cliMine
	}
	if IsRebootTestnetNetwork(m.Network) {
		return true
	}
	return m.Mine
}

// PreferGPUMining reports whether the in-process miner should use OpenCL/CUDA when available.
// Config key remains "gpuminer" for compatibility; path-based external spawn is retired.
func PreferGPUMining(m Merged) bool {
	if !m.GpuMiner {
		return false
	}
	return NormalizeGpuMinerDevice(m.GpuMinerDevice) != "cpu"
}

// NormalizeGpuMinerDevice returns cpu|gpu (default gpu when preferring accelerator).
func NormalizeGpuMinerDevice(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "cpu":
		return "cpu"
	case "gpu", "":
		return "gpu"
	default:
		return "gpu"
	}
}
