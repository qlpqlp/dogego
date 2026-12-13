// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"os"
	"path/filepath"
	"testing"

	"dogego/config"
)

func TestPersistSettingsConfigEnablesBothNetworks(t *testing.T) {
	dir := t.TempDir()
	confPath := filepath.Join(dir, config.FileName)
	posted := config.File{
		DataDir:             dir,
		Network:             "mainnet",
		NodeMode:            "full",
		WebUI:               "localhost:2013",
		Port:                23456,
		UACommentTipAddress: "DKznsfbYgqKSg6FW1wHhAJxwHF6VSDkHGS",
	}
	if err := os.MkdirAll(filepath.Join(dir, "mainnet"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mainnet", "web_security.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := persistSettingsConfig(posted, confPath, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Note == "" {
		t.Fatal("expected a dual restart note")
	}
	inst, err := config.LoadInstances(dir)
	if err != nil || len(inst.Instances) != 2 {
		t.Fatalf("instances: %+v err=%v", inst.Instances, err)
	}
	mainDisk, err := config.LoadFile(filepath.Join(dir, config.DualMainnetConfName))
	if err != nil {
		t.Fatal(err)
	}
	testDisk, err := config.LoadFile(filepath.Join(dir, config.DualTestnetConfName))
	if err != nil {
		t.Fatal(err)
	}
	if mainDisk.Network != "mainnet" || mainDisk.Port != 23456 || mainDisk.WebUI != config.DualMainnetWebUI {
		t.Fatalf("mainnet file: network=%s port=%d webui=%s", mainDisk.Network, mainDisk.Port, mainDisk.WebUI)
	}
	if mainDisk.UACommentTipAddress == "" {
		t.Fatal("mainnet tip address was cleared")
	}
	if testDisk.Network != "testnet" || testDisk.Port != 0 || testDisk.WebUI != config.DualTestnetWebUI {
		t.Fatalf("testnet file: network=%s port=%d webui=%s", testDisk.Network, testDisk.Port, testDisk.WebUI)
	}
	if testDisk.UACommentTipAddress == "" || testDisk.UACommentTipAddress == "DKznsfbYgqKSg6FW1wHhAJxwHF6VSDkHGS" || !validMiningAddress(testDisk.UACommentTipAddress, "testnet") {
		t.Fatalf("testnet tip should be a new testnet wallet tip, got %q", testDisk.UACommentTipAddress)
	}
	if testDisk.MiningAddress != testDisk.UACommentTipAddress {
		t.Fatalf("testnet mining address %q should be the new wallet tip %q", testDisk.MiningAddress, testDisk.UACommentTipAddress)
	}
	if !testDisk.Mine {
		t.Fatal("new testnet should mine, same as the wizard")
	}
	if _, err := os.Stat(filepath.Join(dir, "testnet", "web_security.json")); err != nil {
		t.Fatal("dashboard PIN file was not copied to testnet")
	}
	generic, err := config.LoadFile(confPath)
	if err != nil || generic.Network != "mainnet" {
		t.Fatalf("generic conf network=%s err=%v", generic.Network, err)
	}

	// Choosing only mainnet again removes the second node.
	posted.Port = 23456
	if _, err := persistSettingsConfig(posted, confPath, false, ""); err != nil {
		t.Fatal(err)
	}
	inst, err = config.LoadInstances(dir)
	if err != nil || len(inst.Instances) != 0 {
		t.Fatalf("instances after single: %+v err=%v", inst.Instances, err)
	}
}

func TestPrepareSettingsDualKeepsExistingOtherNetwork(t *testing.T) {
	dir := t.TempDir()
	existing := config.File{
		DataDir:  dir,
		Network:  "testnet",
		NodeMode: "full",
		WebUI:    "localhost:2014",
		Port:     44500,
		RPCAddr:  "127.0.0.1:44555",
		Mine:     false,
	}
	if err := config.Save(filepath.Join(dir, config.DualTestnetConfName), existing); err != nil {
		t.Fatal(err)
	}
	posted := config.File{
		DataDir:  dir,
		Network:  "mainnet",
		NodeMode: "full",
		Port:     23000,
		Mine:     true,
	}
	_, testnet, _, _, _, err := prepareSettingsDual(posted, "")
	if err != nil {
		t.Fatal(err)
	}
	if testnet.Port != 44500 || testnet.Mine {
		t.Fatalf("existing testnet port=%d mine=%v", testnet.Port, testnet.Mine)
	}
	if !validMiningAddress(testnet.MiningAddress, "testnet") {
		t.Fatalf("missing testnet wallet should mine to a new testnet tip, got %q", testnet.MiningAddress)
	}
	if _, err := os.Stat(filepath.Join(dir, "testnet", "wallet.json")); err != nil {
		t.Fatal("testnet wallet was not created")
	}

	kept := testnet.MiningAddress
	existing.MiningAddress = kept
	if err := config.Save(filepath.Join(dir, config.DualTestnetConfName), existing); err != nil {
		t.Fatal(err)
	}
	posted.MiningAddress = "DKznsfbYgqKSg6FW1wHhAJxwHF6VSDkHGS"
	_, testnet, _, _, _, err = prepareSettingsDual(posted, "")
	if err != nil {
		t.Fatal(err)
	}
	if testnet.MiningAddress != kept {
		t.Fatalf("existing testnet wallet mining address changed from %q to %q", kept, testnet.MiningAddress)
	}
}

func TestDualSaveKeepsMainnetTip(t *testing.T) {
	const tip = "DMqqEuMbrJ5Ege5rcwFwbffvMupqUyiBgg"
	dir := t.TempDir()
	confPath := filepath.Join(dir, config.FileName)
	posted := config.File{
		DataDir:             dir,
		Network:             "both",
		NodeMode:            "full",
		UACommentTipAddress: tip,
	}
	dual, other := acceptDualSettingsPost(&posted, false, "mainnet")
	if !dual || posted.Network != "mainnet" || other != "" || posted.UACommentTipAddress != tip {
		t.Fatalf("both should validate the tip on mainnet: dual=%v network=%s other=%q tip=%q", dual, posted.Network, other, posted.UACommentTipAddress)
	}
	if err := config.ValidateAndNormalize(&posted); err != nil {
		t.Fatal(err)
	}
	if _, err := persistSettingsConfig(posted, confPath, true, other); err != nil {
		t.Fatal(err)
	}
	mainDisk, err := config.LoadFile(filepath.Join(dir, config.DualMainnetConfName))
	if err != nil {
		t.Fatal(err)
	}
	testDisk, err := config.LoadFile(filepath.Join(dir, config.DualTestnetConfName))
	if err != nil {
		t.Fatal(err)
	}
	if mainDisk.UACommentTipAddress != tip {
		t.Fatalf("mainnet tip = %q", mainDisk.UACommentTipAddress)
	}
	if testDisk.UACommentTipAddress == "" || testDisk.UACommentTipAddress == tip || !validMiningAddress(testDisk.UACommentTipAddress, "testnet") {
		t.Fatalf("testnet tip should be a new testnet wallet tip, got %q", testDisk.UACommentTipAddress)
	}
	if testDisk.MiningAddress != testDisk.UACommentTipAddress {
		t.Fatalf("testnet mining %q tip %q", testDisk.MiningAddress, testDisk.UACommentTipAddress)
	}

	// The same address must not fail the save when the posted network is testnet.
	dir = t.TempDir()
	confPath = filepath.Join(dir, config.FileName)
	posted = config.File{
		DataDir:             dir,
		Network:             "testnet",
		NodeMode:            "full",
		UACommentTipAddress: tip,
	}
	dual, other = acceptDualSettingsPost(&posted, true, "mainnet")
	if !dual || other != tip || posted.UACommentTipAddress != "" {
		t.Fatalf("testnet post should hold the mainnet tip for the other chain: dual=%v other=%q tip=%q", dual, other, posted.UACommentTipAddress)
	}
	if err := config.ValidateAndNormalize(&posted); err != nil {
		t.Fatal(err)
	}
	if _, err := persistSettingsConfig(posted, confPath, true, other); err != nil {
		t.Fatal(err)
	}
	mainDisk, err = config.LoadFile(filepath.Join(dir, config.DualMainnetConfName))
	if err != nil {
		t.Fatal(err)
	}
	testDisk, err = config.LoadFile(filepath.Join(dir, config.DualTestnetConfName))
	if err != nil {
		t.Fatal(err)
	}
	if mainDisk.UACommentTipAddress != tip || testDisk.UACommentTipAddress != "" {
		t.Fatalf("mainnet tip=%q testnet tip=%q", mainDisk.UACommentTipAddress, testDisk.UACommentTipAddress)
	}
	if mainDisk.MiningAddress == "" || mainDisk.MiningAddress == tip || !validMiningAddress(mainDisk.MiningAddress, "mainnet") {
		t.Fatalf("fresh mainnet mining address = %q", mainDisk.MiningAddress)
	}
}
