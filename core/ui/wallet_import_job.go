// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"dogego/applog"
	"dogego/chain"
	"dogego/wallet"
)

// walletImportJob is the in-process import of a wallet.dat or wallet.json.
// Closing the browser does not stop it.
var walletImportJob struct {
	mu       sync.Mutex
	running  bool
	phase    string
	kind     string
	detail   string
	err      string
	rescan   bool
	rescanAt int64
}

func walletImportJobSnapshot() map[string]any {
	walletImportJob.mu.Lock()
	defer walletImportJob.mu.Unlock()
	if walletImportJob.phase == "" && !walletImportJob.running {
		return nil
	}
	out := map[string]any{
		"wallet_importing":     walletImportJob.running && (walletImportJob.phase == "importing" || walletImportJob.phase == "locking"),
		"wallet_import_phase":  walletImportJob.phase,
		"wallet_import_kind":   walletImportJob.kind,
		"wallet_import_detail": walletImportJob.detail,
	}
	if walletImportJob.err != "" {
		out["wallet_import_error"] = walletImportJob.err
	}
	if walletImportJob.rescan {
		out["wallet_import_rescan_from"] = walletImportJob.rescanAt
	}
	return out
}

func attachWalletImportStatus(out map[string]any) {
	snap := walletImportJobSnapshot()
	if out == nil || snap == nil {
		return
	}
	for k, v := range snap {
		out[k] = v
	}
}

func setWalletImportJob(running bool, phase, kind, detail, errText string) {
	walletImportJob.mu.Lock()
	walletImportJob.running = running
	walletImportJob.phase = phase
	if kind != "" {
		walletImportJob.kind = kind
	}
	walletImportJob.detail = detail
	walletImportJob.err = errText
	walletImportJob.mu.Unlock()
}

type walletImportRequest struct {
	kind       string
	path       string
	passphrase string
	viaCore    bool
	rescan     bool
	start      int64
}

func startBackgroundWalletImport(cfg StartConfig, req walletImportRequest) error {
	w := cfg.ActiveWallet()
	if w == nil {
		return fmt.Errorf("wallet disabled")
	}
	walletImportJob.mu.Lock()
	if walletImportJob.running {
		walletImportJob.mu.Unlock()
		return errWalletImportBusy
	}
	walletImportJob.running = true
	walletImportJob.phase = "importing"
	walletImportJob.kind = req.kind
	walletImportJob.detail = "Adding keys. You can close this page. The node keeps importing."
	walletImportJob.err = ""
	walletImportJob.rescan = req.rescan
	walletImportJob.rescanAt = req.start
	walletImportJob.mu.Unlock()

	if err := w.HoldImportUnlock(); err != nil {
		setWalletImportJob(false, "error", req.kind, "", err.Error())
		return err
	}
	go runWalletImportJob(cfg, w, req)
	return nil
}

var errWalletImportBusy = errors.New("a wallet import is already running")

func runWalletImportJob(cfg StartConfig, w *wallet.Disk, req walletImportRequest) {
	defer w.EndImportUnlock()
	defer func() {
		if rec := recover(); rec != nil {
			msg := fmt.Sprintf("import stopped: %v", rec)
			setWalletImportJob(false, "error", req.kind, msg, msg)
			applog.Line("wallet", msg)
		}
	}()
	label := importKindLabel(req.kind)
	applog.Line("wallet", "import started: "+label)
	setWalletImportJob(true, "importing", req.kind, "Adding keys from "+label+". You can close the browser. The node keeps going.", "")

	var detail string
	var err error
	switch req.kind {
	case "walletdat":
		detail, err = importWalletDatJob(cfg, req)
	case "walletjson":
		detail, err = importWalletJSONJob(cfg, w, req)
	default:
		err = fmt.Errorf("unknown import")
	}
	if err != nil {
		setWalletImportJob(false, "error", req.kind, err.Error(), err.Error())
		applog.Line("wallet", "import failed: "+err.Error())
		return
	}
	applog.Line("wallet", "import stored keys ("+detail+")")

	setWalletImportJob(true, "locking", req.kind, "Keys are saved. Locking the wallet. The rescan uses the public addresses and does not need the spend keys.", "")
	applog.Line("wallet", "import locking the wallet")
	if w.IsEncrypted() {
		if lockErr := w.Lock(); lockErr != nil {
			setWalletImportJob(false, "error", req.kind, lockErr.Error(), lockErr.Error())
			applog.Line("wallet", "import lock failed: "+lockErr.Error())
			return
		}
		applog.Line("wallet", "import locked the wallet")
	} else {
		applog.Line("wallet", "import left the wallet unlocked because the wallet file is not encrypted")
	}

	if !req.rescan {
		setWalletImportJob(false, "done", req.kind, "Keys are saved. Rescan was not requested.", "")
		applog.Line("wallet", "import finished without a rescan")
		return
	}
	if err := startWalletRescanAsync(cfg, req.start); err != nil {
		msg := "Keys are saved and the wallet is locked. A history scan is already running. When it finishes, start a rescan from block " + fmt.Sprintf("%d", req.start) + " so the new addresses are included."
		if !errors.Is(err, errWalletRescanBusy) {
			msg = "Keys are saved. Rescan did not start: " + err.Error()
		}
		setWalletImportJob(false, "error", req.kind, msg, msg)
		applog.Line("wallet", "import rescan not started: "+err.Error())
		return
	}
	msg := fmt.Sprintf("Keys are saved and the wallet is locked. Rescan is running from block %d.", req.start)
	setWalletImportJob(false, "rescan", req.kind, msg, "")
	applog.Line("wallet", fmt.Sprintf("import rescan from block %d", req.start))
}

func importKindLabel(kind string) string {
	switch kind {
	case "walletjson":
		return "wallet.json"
	default:
		return "wallet.dat"
	}
}

func importWalletDatJob(cfg StartConfig, req walletImportRequest) (string, error) {
	if cfg.RPCInvoke == nil {
		return "", fmt.Errorf("wallet or RPC not ready")
	}
	pathJ, _ := json.Marshal(req.path)
	opts := map[string]any{"rescan": false}
	if req.viaCore {
		opts["via_core_rpc"] = true
	}
	if pass := strings.TrimSpace(req.passphrase); pass != "" {
		opts["passphrase"] = pass
	}
	optsJ, _ := json.Marshal(opts)
	out := cfg.RPCInvoke("dogego_importwalletdat", []json.RawMessage{pathJ, optsJ})
	if errObj, ok := out["error"].(map[string]interface{}); ok && errObj != nil {
		msg, _ := errObj["message"].(string)
		if msg == "" {
			msg = "wallet.dat import failed"
		}
		return "", errors.New(msg)
	}
	return importResultDetail(out["result"]), nil
}

func importWalletJSONJob(cfg StartConfig, w *wallet.Disk, req walletImportRequest) (string, error) {
	wifVer, err := wifVersion(cfg)
	if err != nil {
		return "", err
	}
	merged, err := wallet.MergeWalletJSON(w, req.path, req.passphrase, wifVer)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("wallet.json keys=%d public scripts added=%d", merged.Keys, merged.Scripts), nil
}

func importResultDetail(res any) string {
	m, ok := res.(map[string]any)
	if !ok {
		return "wallet.dat"
	}
	parts := []string{"wallet.dat"}
	if n, ok := m["keys_imported"]; ok {
		parts = append(parts, fmt.Sprintf("keys_imported=%v", n))
	}
	if m["via_native_bdb"] == true {
		parts = append(parts, "native BDB")
	}
	return strings.Join(parts, " ")
}

func wifVersion(cfg StartConfig) (byte, error) {
	net, err := chain.ParseNetwork(cfg.Network)
	if err != nil {
		net = chain.MainnetDogecoin
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return 0, err
	}
	return p.PrivKeyWIFVersion, nil
}

func writeWalletImportStatus(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	snap := walletImportJobSnapshot()
	if snap == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"running": false})
		return
	}
	snap["running"] = snap["wallet_importing"]
	_ = json.NewEncoder(w).Encode(snap)
}
