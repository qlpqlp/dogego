// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"dogego/chain"
	"dogego/config"
	"dogego/store"
)

// setupNetworkData describes DogeGo chain data already present for one network.
type setupNetworkData struct {
	Network        string `json:"network"`
	HeaderTip      int64  `json:"header_tip"`
	BodyTip        int64  `json:"body_tip"`
	RawBlocks      bool   `json:"rawblocks"`
	Chainstate     bool   `json:"chainstate"`
	Wallet         bool   `json:"wallet"`
	HasAnyData     bool   `json:"has_data"`
	ChainDirectory string `json:"chain_dir"`
}

type setupDataDirReport struct {
	DataDir    string             `json:"datadir"`
	Exists     bool               `json:"exists"`
	Networks   []setupNetworkData `json:"networks"`
	CoreLayout bool               `json:"core_layout,omitempty"`
	DualConfs  []string           `json:"dual_confs,omitempty"`
}

// inspectSetupDataDir reports existing DogeGo data under dataDir without creating
// or modifying anything, so the wizard can tell the operator it will be reused.
func inspectSetupDataDir(dataDir string) setupDataDirReport {
	dataDir = strings.TrimSpace(dataDir)
	rep := setupDataDirReport{Networks: []setupNetworkData{}}
	if dataDir == "" {
		return rep
	}
	if abs, err := config.ResolveDataDir(dataDir); err == nil && abs != "" {
		dataDir = abs
	}
	rep.DataDir = dataDir
	if st, err := os.Stat(dataDir); err != nil || !st.IsDir() {
		return rep
	}
	rep.Exists = true
	for _, slug := range []string{"mainnet", "testnet"} {
		net, err := chain.ParseNetwork(slug)
		if err != nil {
			continue
		}
		sub, err := chain.ChainDataDirName(net)
		if err != nil {
			continue
		}
		root := filepath.Join(dataDir, sub)
		nd := setupNetworkData{Network: slug, HeaderTip: -1, BodyTip: -1, ChainDirectory: root}
		if st, err := os.Stat(filepath.Join(root, "headers.bin")); err == nil && st.Mode().IsRegular() && st.Size() >= 80 {
			nd.HeaderTip = st.Size()/80 - 1
		}
		if cp, err := store.LoadRawBlockSyncCheckpoint(root); err == nil && cp.ContiguousRawHeight > 0 {
			nd.BodyTip = cp.ContiguousRawHeight
		}
		nd.RawBlocks = dirHasEntries(filepath.Join(root, "rawblocks"))
		nd.Chainstate = dirHasEntries(store.UtxoChainstateDir(root))
		if ok, err := setupWalletExists(dataDir, slug); err == nil {
			nd.Wallet = ok
		}
		nd.HasAnyData = nd.HeaderTip >= 0 || nd.RawBlocks || nd.Chainstate || nd.Wallet
		rep.Networks = append(rep.Networks, nd)
	}
	rep.CoreLayout = dirHasEntries(filepath.Join(dataDir, "blocks")) || dirHasEntries(filepath.Join(dataDir, "chainstate"))
	for _, name := range []string{config.DualMainnetConfName, config.DualTestnetConfName} {
		if st, err := os.Stat(filepath.Join(dataDir, name)); err == nil && st.Mode().IsRegular() {
			rep.DualConfs = append(rep.DualConfs, name)
		}
	}
	return rep
}

// dirHasEntries reads at most one entry so large rawblocks folders stay cheap.
func dirHasEntries(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	names, _ := f.Readdirnames(1)
	return len(names) > 0
}

func registerSetupDataDirInspect(mux *http.ServeMux) {
	mux.HandleFunc("/api/setup/datadir-inspect", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			DataDir string `json:"datadir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(inspectSetupDataDir(req.DataDir))
	})
}
