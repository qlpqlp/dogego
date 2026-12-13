// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"testing"

	"dogego/config"
)

func TestBuildDualInstanceConfigsSplitsAddNodePorts(t *testing.T) {
	dir := t.TempDir()
	base := config.File{
		DataDir: dir,
		AddedNodes: []string{
			"main.example:22556",
			"test.example:44556",
			"both.example",
			"custom.example:33333",
			"[2001:db8::1]:22556",
		},
	}
	mainnet, testnet, _, _, _, err := buildDualInstanceConfigs(base, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !hasAddNode(mainnet.AddedNodes, "main.example:22556") || hasAddNode(mainnet.AddedNodes, "test.example:44556") {
		t.Fatalf("mainnet addnode: %v", mainnet.AddedNodes)
	}
	if hasAddNode(testnet.AddedNodes, "main.example:22556") || hasAddNode(testnet.AddedNodes, "[2001:db8::1]:22556") {
		t.Fatalf("testnet kept a mainnet port: %v", testnet.AddedNodes)
	}
	if !hasAddNode(testnet.AddedNodes, "test.example:44556") || !hasAddNode(testnet.AddedNodes, "both.example") || !hasAddNode(testnet.AddedNodes, "custom.example:33333") {
		t.Fatalf("testnet addnode: %v", testnet.AddedNodes)
	}
	if !hasAddNode(mainnet.AddedNodes, "both.example") || !hasAddNode(mainnet.AddedNodes, "custom.example:33333") {
		t.Fatalf("mainnet dropped a shared peer: %v", mainnet.AddedNodes)
	}
}

func TestBuildDualInstanceConfigsClearsForeignMiningAddress(t *testing.T) {
	dir := t.TempDir()
	const testnetAddr = "TXJrBeG9KGbro7fF67KUYstFvojdTLUPkM"
	if !validMiningAddress(testnetAddr, "testnet") {
		t.Fatal("fixture must be a valid reboot-testnet P2PKH")
	}
	base := config.File{
		DataDir:       dir,
		MiningAddress: testnetAddr,
	}
	mainnet, testnet, _, _, _, err := buildDualInstanceConfigs(base, dir)
	if err != nil {
		t.Fatal(err)
	}
	if mainnet.MiningAddress != "" {
		t.Fatalf("mainnet kept foreign testnet miningaddress %q", mainnet.MiningAddress)
	}
	if testnet.MiningAddress != testnetAddr {
		t.Fatalf("testnet miningaddress=%q want %q", testnet.MiningAddress, testnetAddr)
	}
}

func hasAddNode(nodes []string, want string) bool {
	for _, n := range nodes {
		if n == want {
			return true
		}
	}
	return false
}
