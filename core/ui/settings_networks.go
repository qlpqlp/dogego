// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dogego/chain"
	"dogego/config"
	"dogego/launch"
	"dogego/wallet"
)

// settingsPersistResult is where Settings wrote the config and which file login autostart should launch.
type settingsPersistResult struct {
	SavedTo  string
	AutoFile config.File
	AutoPath string
	Note     string
}

// persistSettingsConfig writes one network, or both, from the Settings form.
// dual matches the wizard: mainnet on localhost:2013 and testnet on localhost:2014, sharing the data folder.
func persistSettingsConfig(f config.File, confPath string, dual bool, otherNetworkTip string) (settingsPersistResult, error) {
	res := settingsPersistResult{SavedTo: confPath, AutoFile: f, AutoPath: confPath}
	if strings.TrimSpace(confPath) == "" {
		return res, fmt.Errorf("no config save path")
	}
	if !dual {
		stopOtherSettingsInstances(f.DataDir, f.Network)
		if err := config.Save(confPath, f); err != nil {
			return res, err
		}
		return res, nil
	}
	mainnet, testnet, instances, mainPath, testPath, err := prepareSettingsDual(f, otherNetworkTip)
	if err != nil {
		return res, err
	}
	if err := config.ValidateAndNormalize(&mainnet); err != nil {
		return res, fmt.Errorf("mainnet: %w", err)
	}
	if err := config.ValidateAndNormalize(&testnet); err != nil {
		return res, fmt.Errorf("testnet: %w", err)
	}
	if err := config.Save(mainPath, mainnet); err != nil {
		return res, err
	}
	if err := config.Save(testPath, testnet); err != nil {
		return res, err
	}
	if err := config.SaveInstances(f.DataDir, instances); err != nil {
		return res, err
	}
	proc := mainnet
	if strings.EqualFold(filepath.Base(confPath), config.DualTestnetConfName) {
		proc = testnet
	}
	if err := config.Save(confPath, proc); err != nil {
		return res, err
	}
	copyDashboardPINBothWays(f.DataDir)
	res.AutoFile = mainnet
	res.AutoPath = mainPath
	if !strings.EqualFold(filepath.Base(confPath), config.DualTestnetConfName) {
		res.AutoPath = confPath
	}
	res.Note = "Restart to run both networks. Mainnet dashboard: " + mainnet.WebUI + ". Testnet dashboard: " + testnet.WebUI + "."
	if canonicalSettingsNetwork(f.Network) == "testnet" && proc.Network == "mainnet" {
		res.Note = "Restart to run both networks. This window comes back as mainnet on " + mainnet.WebUI + ". Testnet opens on " + testnet.WebUI + "."
	}
	return res, nil
}

// acceptDualSettingsPost treats network "both" as a dual save and keeps a tip
// address off the live-network check when that address belongs to the other chain.
// The returned tip is applied to the matching chain inside prepareSettingsDual.
func acceptDualSettingsPost(f *config.File, dual bool, liveNetwork string) (bool, string) {
	if f == nil {
		return dual, ""
	}
	if strings.EqualFold(strings.TrimSpace(f.Network), "both") {
		dual = true
		if strings.TrimSpace(liveNetwork) == "" {
			liveNetwork = "mainnet"
		}
		f.Network = liveNetwork
	}
	if !dual {
		return false, ""
	}
	if _, err := chain.ParseNetwork(strings.TrimSpace(f.Network)); err != nil {
		if strings.TrimSpace(liveNetwork) == "" {
			liveNetwork = "mainnet"
		}
		f.Network = liveNetwork
	}
	return true, retainDualTipForOtherNetwork(f)
}

// retainDualTipForOtherNetwork blanks a tip that must not be checked against the
// live network. It returns the address when the other chain can keep it.
func retainDualTipForOtherNetwork(f *config.File) string {
	if f == nil {
		return ""
	}
	tip := strings.TrimSpace(f.UACommentTipAddress)
	if tip == "" || config.ValidateUACommentTip(tip, f.Network) == nil {
		return ""
	}
	other := "testnet"
	if canonicalSettingsNetwork(f.Network) == "testnet" {
		other = "mainnet"
	}
	belongsOther := config.ValidateUACommentTip(tip, other) == nil
	if belongsOther || f.UACommentUseNodeTipEnabled() {
		f.UACommentTipAddress = ""
	}
	if belongsOther {
		return tip
	}
	return ""
}

func prepareSettingsDual(posted config.File, otherNetworkTip string) (mainnet, testnet config.File, instances config.InstancesFile, mainPath, testPath string, err error) {
	mainnet, testnet, instances, mainPath, testPath, err = buildDualInstanceConfigs(posted, posted.DataDir)
	if err != nil {
		return
	}
	src := canonicalSettingsNetwork(posted.Network)
	mainExists := false
	testExists := false
	if existing, loadErr := config.LoadFile(mainPath); loadErr == nil {
		mainExists = true
		if src != "mainnet" {
			mainnet.Port = existing.Port
			mainnet.Mine = existing.Mine
			mainnet.RPCAddr = existing.RPCAddr
			mainnet.UACommentTipAddress = existing.UACommentTipAddress
			mainnet.MiningAddress = existing.MiningAddress
			if strings.TrimSpace(existing.WebUI) != "" {
				mainnet.WebUI = existing.WebUI
			}
		}
	}
	if existing, loadErr := config.LoadFile(testPath); loadErr == nil {
		testExists = true
		if src != "testnet" {
			testnet.Port = existing.Port
			testnet.Mine = existing.Mine
			testnet.RPCAddr = existing.RPCAddr
			testnet.UACommentTipAddress = existing.UACommentTipAddress
			testnet.MiningAddress = existing.MiningAddress
			if strings.TrimSpace(existing.WebUI) != "" {
				testnet.WebUI = existing.WebUI
			}
		}
	}
	if src == "mainnet" {
		mainnet.Port = posted.Port
		mainnet.Mine = posted.Mine
		mainnet.RPCAddr = strings.TrimSpace(posted.RPCAddr)
		mainnet.UACommentTipAddress = posted.UACommentTipAddress
		mainnet.MiningAddress = posted.MiningAddress
		if !testExists {
			testnet.Port = 0
		}
	} else {
		testnet.Port = posted.Port
		testnet.Mine = posted.Mine
		testnet.RPCAddr = strings.TrimSpace(posted.RPCAddr)
		testnet.UACommentTipAddress = posted.UACommentTipAddress
		testnet.MiningAddress = posted.MiningAddress
		if !mainExists {
			mainnet.Port = 0
			mainnet.Mine = false
		}
	}
	mainWantTip := mainnet.UACommentPublishTip()
	testWantTip := testnet.UACommentPublishTip()
	applyDualNetworkTip(&mainnet, "mainnet", otherNetworkTip)
	applyDualNetworkTip(&testnet, "testnet", otherNetworkTip)
	if src != "mainnet" && freshDualChain(posted.DataDir, "mainnet") {
		applyFreshMiningTip(&mainnet, mainWantTip)
	} else {
		clearForeignMiningAddress(&mainnet)
	}
	if src != "testnet" && freshDualChain(posted.DataDir, "testnet") {
		applyFreshMiningTip(&testnet, testWantTip)
	} else {
		clearForeignMiningAddress(&testnet)
	}
	return
}

// freshDualChain is true when this network has no chain folder yet, or a folder
// with no wallet. That side must mine to a new wallet tip, not the other chain's address.
func freshDualChain(dataDir, network string) bool {
	dir, err := chainDataDir(dataDir, network)
	if err != nil || strings.TrimSpace(dir) == "" {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return true
	}
	_, err = os.Stat(filepath.Join(dir, "wallet.json"))
	return err != nil
}

func validMiningAddress(addr, network string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	net, err := chain.ParseNetwork(network)
	if err != nil {
		return false
	}
	p, err := chain.ParamsFor(net)
	if err != nil || p.PubkeyHashAddrID == 0 {
		return false
	}
	ver, _, err := chain.Base58CheckDecode(addr)
	return err == nil && ver == p.PubkeyHashAddrID
}

func clearForeignMiningAddress(f *config.File) {
	if f == nil {
		return
	}
	if strings.TrimSpace(f.MiningAddress) != "" && !validMiningAddress(f.MiningAddress, f.Network) {
		f.MiningAddress = ""
	}
}

// applyFreshMiningTip creates this chain's wallet when it is missing and points
// mining at that wallet's node tip. A copied mainnet address is never kept.
func applyFreshMiningTip(f *config.File, publish bool) {
	clearForeignMiningAddress(f)
	if f == nil || f.NoWallet {
		return
	}
	net, err := chain.ParseNetwork(strings.TrimSpace(f.Network))
	if err != nil {
		return
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return
	}
	wpath, err := ensureSetupWallet(f.DataDir, f.Network)
	if err != nil {
		return
	}
	addr, err := wallet.EnableNodeTipFromPath(wpath, p.PubkeyHashAddrID)
	if err != nil || !validMiningAddress(addr, f.Network) {
		return
	}
	f.MiningAddress = addr
	if publish {
		on := true
		f.UACommentUseNodeTip = &on
		f.UACommentTipAddress = addr
	}
}

func applyDualNetworkTip(f *config.File, network, extra string) {
	if f == nil {
		return
	}
	if config.ValidateUACommentTip(f.UACommentTipAddress, network) != nil {
		f.UACommentTipAddress = ""
	}
	extra = strings.TrimSpace(extra)
	if f.UACommentTipAddress == "" && extra != "" && config.ValidateUACommentTip(extra, network) == nil {
		f.UACommentTipAddress = extra
	}
}

func canonicalSettingsNetwork(network string) string {
	n := strings.ToLower(strings.TrimSpace(network))
	if n == "testnet" || n == "reboottestnet" {
		return "testnet"
	}
	return "mainnet"
}

func stopOtherSettingsInstances(dataDir, keepNetwork string) {
	inst, err := config.LoadInstances(dataDir)
	if err != nil || len(inst.Instances) == 0 {
		return
	}
	keep := canonicalSettingsNetwork(keepNetwork)
	for _, e := range inst.Instances {
		if canonicalSettingsNetwork(e.Network) == keep {
			continue
		}
		launch.ShutdownWebUI(e.WebUI, e.Network)
	}
	_ = config.RemoveInstances(dataDir)
}

func copyDashboardPINBothWays(dataDir string) {
	copyDashboardPINIfMissing(dataDir, "mainnet", "testnet")
	copyDashboardPINIfMissing(dataDir, "testnet", "mainnet")
}

func copyDashboardPINIfMissing(dataDir, fromNet, toNet string) {
	fromDir, err := chainDataDir(dataDir, fromNet)
	if err != nil {
		return
	}
	toDir, err := chainDataDir(dataDir, toNet)
	if err != nil {
		return
	}
	src := filepath.Join(fromDir, "web_security.json")
	dst := filepath.Join(toDir, "web_security.json")
	if _, err := os.Stat(dst); err == nil {
		return
	}
	b, err := os.ReadFile(src)
	if err != nil || len(b) == 0 {
		return
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(b, &doc) != nil {
		return
	}
	// The PIN hash can be shared. WebAuthn credentials are tied to the dashboard origin
	// (localhost:2013 vs localhost:2014), so they are not copied.
	delete(doc, "webauthn_enabled")
	delete(doc, "webauthn_user_id")
	delete(doc, "webauthn_credentials")
	delete(doc, "failed_attempts")
	delete(doc, "locked_until")
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(toDir, 0o700); err != nil {
		return
	}
	_ = os.WriteFile(dst, append(out, '\n'), 0o600)
}

func settingsDualInstance(dataDir string) bool {
	inst, err := config.LoadInstances(dataDir)
	return err == nil && len(inst.Instances) >= 2
}

func settingsLiveNetwork(cfg StartConfig) string {
	if n := strings.TrimSpace(cfg.Network); n != "" {
		if _, err := chain.ParseNetwork(n); err == nil {
			return n
		}
	}
	if n := strings.TrimSpace(cfg.EffectiveFile.Network); n != "" {
		if _, err := chain.ParseNetwork(n); err == nil {
			return n
		}
	}
	return "mainnet"
}

func chainDataDir(dataDir, network string) (string, error) {
	net, err := chain.ParseNetwork(network)
	if err != nil {
		return "", err
	}
	name, err := chain.ChainDataDirName(net)
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSpace(dataDir), name), nil
}
