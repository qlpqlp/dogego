// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"net"
	"path/filepath"
	"strconv"
	"strings"

	"dogego/config"
)

func buildDualInstanceConfigs(base config.File, dataDir string) (mainnet, testnet config.File, instances config.InstancesFile, mainConfPath, testConfPath string, err error) {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return mainnet, testnet, instances, "", "", err
	}
	if abs, resolveErr := config.ResolveDataDir(dataDir); resolveErr == nil && abs != "" {
		dataDir = abs
	}
	mainnet = base
	mainnet.DataDir = dataDir
	mainnet.Network = "mainnet"
	mainnet.WebUI = config.DualMainnetWebUI
	mainnet.Mine = false
	mainnet.RPCAddr = config.DefaultRPCListenAddr("mainnet")
	mainnet.AddedNodes = addNodesForNetwork(base.AddedNodes, "mainnet")

	testnet = base
	testnet.DataDir = dataDir
	testnet.Network = "testnet"
	testnet.WebUI = config.DualTestnetWebUI
	testnet.AddedNodes = addNodesForNetwork(base.AddedNodes, "testnet")
	config.ApplyTestnetAutoMine(&testnet)
	testnet.RPCAddr = config.DefaultRPCListenAddr("testnet")

	mainConfPath = filepath.Join(dataDir, config.DualMainnetConfName)
	testConfPath = filepath.Join(dataDir, config.DualTestnetConfName)

	// Wizard form values are shared before split: a testnet T… address must not
	// land in dogecoinconf.mainnet.json (and the reverse). Settings dual-save
	// already clears this; first-run dual setup must too.
	clearForeignMiningAddress(&mainnet)
	clearForeignMiningAddress(&testnet)

	instances = config.InstancesFile{
		Instances: []config.InstanceEntry{
			{Network: "mainnet", WebUI: mainnet.WebUI, ConfPath: mainConfPath, Label: "Mainnet"},
			{Network: "testnet", WebUI: testnet.WebUI, ConfPath: testConfPath, Label: "Testnet"},
		},
	}
	return mainnet, testnet, instances, mainConfPath, testConfPath, nil
}

// addNodesForNetwork drops peers whose explicit port is the other network's
// default P2P port. A copied addnode of host:22556 must not be dialed by testnet
// (magic fdd4dce1 against mainnet c0c0c0c0). Host-only entries stay: dial uses
// the network default port. Custom ports that are not 22556 or 44556 stay on both.
func addNodesForNetwork(nodes []string, network string) []string {
	if len(nodes) == 0 {
		return nil
	}
	drop := config.DefaultP2PPort("testnet")
	if strings.EqualFold(strings.TrimSpace(network), "testnet") {
		drop = config.DefaultP2PPort("mainnet")
	}
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if port, ok := addNodeExplicitPort(n); ok && port == drop {
			continue
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func addNodeExplicitPort(hostport string) (int, bool) {
	_, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

func instancesForAPI(dataDir, currentNetwork string) []map[string]any {
	inst, err := config.LoadInstances(dataDir)
	if err != nil || len(inst.Instances) == 0 {
		return nil
	}
	cur := strings.ToLower(strings.TrimSpace(currentNetwork))
	out := make([]map[string]any, 0, len(inst.Instances))
	for _, e := range inst.Instances {
		url := dashboardURLFromWebUI(e.WebUI, false)
		netSlug := strings.ToLower(strings.TrimSpace(e.Network))
		row := map[string]any{
			"network":   e.Network,
			"webui":     e.WebUI,
			"url":       url,
			"label":     e.Label,
			"current":   netSlug == cur,
			"conf_path": e.ConfPath,
		}
		out = append(out, row)
	}
	return out
}

func dashboardURLFromWebUI(webui string, https bool) string {
	webui = strings.TrimSpace(webui)
	scheme := "http"
	if https {
		scheme = "https"
	}
	if webui == "" {
		return scheme + "://" + config.DefaultWebUIListen + "/"
	}
	if strings.HasPrefix(webui, "http://") || strings.HasPrefix(webui, "https://") {
		if strings.HasSuffix(webui, "/") {
			return webui
		}
		return webui + "/"
	}
	return scheme + "://" + webui + "/"
}
