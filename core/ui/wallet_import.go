// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"dogego/applog"
	"dogego/ui/websecurity"
	"dogego/wallet"
)

func registerWalletImportRoutes(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate) {
	mux.HandleFunc("/api/wallet/import", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if cfg.ActiveWallet() == nil || cfg.RPCInvoke == nil {
			http.Error(w, "wallet disabled", http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Type        string `json:"type"`
			Mnemonic    string `json:"mnemonic"`
			Passphrase  string `json:"passphrase"`
			BIP38       string `json:"bip38"`
			Path        string `json:"path"`
			ViaCoreRPC  *bool  `json:"via_core_rpc"`
			Rescan      *bool  `json:"rescan"`
			StartHeight *int64 `json:"start_height"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		// The server WriteTimeout is 45s. Key import often takes longer, and a
		// deadline that has already passed drops the connection when the handler
		// finally writes. The browser then shows "Failed to fetch" even though
		// the keys were stored, and it never starts the rescan.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		// The Web UI asks for a start height and then calls POST /api/wallet/rescan.
		// Scanning inside this handler holds the request for the whole chain, so the
		// page stays on "Importing…" and never shows the unlock or rescan dialogs.
		// rescan=false is always what the import RPC sees. An explicit rescan=true
		// starts the same background scan after the key is stored.
		rescan := false
		if body.Rescan != nil {
			rescan = *body.Rescan
		}
		noRescan, _ := json.Marshal(false)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		// Imported keys change the wallet script set; drop the cached balance rows.
		defer invalidateWalletUtxoRows()
		switch strings.ToLower(strings.TrimSpace(body.Type)) {
		case "mnemonic", "seed":
			mnJ, _ := json.Marshal(strings.TrimSpace(body.Mnemonic))
			passJ, _ := json.Marshal(body.Passphrase)
			out := cfg.RPCInvoke("dogego_importmnemonic", []json.RawMessage{mnJ, passJ, noRescan})
			finishWalletImport(w, cfg, out, rescan, body.StartHeight)
		case "bip38":
			keyJ, _ := json.Marshal(strings.TrimSpace(body.BIP38))
			passJ, _ := json.Marshal(body.Passphrase)
			out := cfg.RPCInvoke("dogego_importbip38", []json.RawMessage{keyJ, passJ, noRescan})
			finishWalletImport(w, cfg, out, rescan, body.StartHeight)
		case "walletdat", "wallet.dat", "corewallet", "walletjson", "wallet.json":
			path := strings.TrimSpace(body.Path)
			if path == "" {
				http.Error(w, "path required", http.StatusBadRequest)
				return
			}
			kind := "walletdat"
			if strings.Contains(strings.ToLower(strings.TrimSpace(body.Type)), "json") {
				kind = "walletjson"
			}
			start := int64(0)
			if body.StartHeight != nil && *body.StartHeight >= 0 {
				start = *body.StartHeight
			}
			err := startBackgroundWalletImport(cfg, walletImportRequest{
				kind:       kind,
				path:       path,
				passphrase: body.Passphrase,
				viaCore:    body.ViaCoreRPC != nil && *body.ViaCoreRPC,
				rescan:     rescan,
				start:      start,
			})
			if err != nil {
				if errors.Is(err, errWalletImportBusy) {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": true, "background": true, "already_running": true,
					})
					return
				}
				if errors.Is(err, wallet.ErrWalletLocked) {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error": map[string]any{"code": -13, "message": "Please enter the wallet passphrase with walletpassphrase first."},
					})
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "background": true, "started": true,
			})
		default:
			http.Error(w, "type must be mnemonic, bip38, or walletdat", http.StatusBadRequest)
		}
	})

	mux.HandleFunc("/api/wallet/mnemonic/preview", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if cfg.ActiveWallet() == nil {
			http.Error(w, "wallet disabled", http.StatusBadRequest)
			return
		}
		var body struct {
			Mnemonic   string `json:"mnemonic"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		addr, n, err := wallet.PreviewMnemonicReceive(body.Mnemonic, body.Passphrase, cfg.ActiveWallet().P2PKHVersion())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"address": addr,
			"path":    "m/44'/3'/0'/0/0",
			"words":   n,
		})
	})

	mux.HandleFunc("/api/wallet/import/status", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeWalletImportStatus(w)
	})

	mux.HandleFunc("/api/wallet/probe-walletjson", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimSpace(r.URL.Query().Get("path"))
		if path == "" {
			http.Error(w, "path required", http.StatusBadRequest)
			return
		}
		probe, err := wallet.ProbeWalletJSON(path)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if cfg.ActiveWallet() != nil && wallet.SameWalletFile(cfg.ActiveWallet().FilePath(), path) {
			probe.IsCurrentWallet = true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": probe})
	})

	mux.HandleFunc("/api/wallet/probe-walletdat", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if cfg.RPCInvoke == nil {
			http.Error(w, "wallet disabled", http.StatusBadRequest)
			return
		}
		path := strings.TrimSpace(r.URL.Query().Get("path"))
		if r.Method == http.MethodPost {
			var body struct {
				Path string `json:"path"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err == nil && strings.TrimSpace(body.Path) != "" {
				path = strings.TrimSpace(body.Path)
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if path == "" {
			http.Error(w, "path query or JSON body required", http.StatusBadRequest)
			return
		}
		pathJ, _ := json.Marshal(path)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		out := cfg.RPCInvoke("dogego_probewalletdat", []json.RawMessage{pathJ})
		writeRPCBridge(w, out)
	})

	mux.HandleFunc("/api/wallet/addresses", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !requireWalletRead(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if cfg.RPCInvoke == nil {
			_ = json.NewEncoder(w).Encode([]any{})
			return
		}
		out := cfg.RPCInvoke("dogego_listwalletaddresses", nil)
		if errObj, ok := out["error"].(map[string]interface{}); ok && errObj != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(errObj)
			return
		}
		if res, ok := out["result"]; ok {
			_ = json.NewEncoder(w).Encode(res)
			return
		}
		_ = json.NewEncoder(w).Encode([]any{})
	})

	mux.HandleFunc("/api/wallet/labels", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !requireWalletRead(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if cfg.RPCInvoke == nil {
			_ = json.NewEncoder(w).Encode([]any{})
			return
		}
		out := cfg.RPCInvoke("listlabels", nil)
		if errObj, ok := out["error"].(map[string]interface{}); ok && errObj != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(errObj)
			return
		}
		if res, ok := out["result"]; ok {
			_ = json.NewEncoder(w).Encode(res)
			return
		}
		_ = json.NewEncoder(w).Encode([]any{})
	})

	mux.HandleFunc("/api/wallet/address/new", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if cfg.ActiveWallet() == nil {
			http.Error(w, "wallet disabled", http.StatusBadRequest)
			return
		}
		if cfg.RPCInvoke == nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    -1,
					"message": "Wallet is still starting. Wait a few seconds and try again.",
				},
			})
			return
		}
		var body struct {
			Label string `json:"label"`
		}
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid JSON", http.StatusBadRequest)
				return
			}
		}
		labelJ, _ := json.Marshal(strings.TrimSpace(body.Label))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		out := cfg.RPCInvoke("getnewaddress", []json.RawMessage{labelJ})
		writeRPCBridge(w, out)
	})

	mux.HandleFunc("/api/wallet/address/label", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if cfg.ActiveWallet() == nil || cfg.RPCInvoke == nil {
			http.Error(w, "wallet disabled", http.StatusBadRequest)
			return
		}
		var body struct {
			Address string `json:"address"`
			Label   string `json:"label"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		addr := strings.TrimSpace(body.Address)
		if addr == "" {
			http.Error(w, "address required", http.StatusBadRequest)
			return
		}
		addrJ, _ := json.Marshal(addr)
		labelJ, _ := json.Marshal(body.Label)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		out := cfg.RPCInvoke("setlabel", []json.RawMessage{addrJ, labelJ})
		writeRPCBridge(w, out)
	})

	mux.HandleFunc("/api/wallet/address/remove", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		disk := cfg.ActiveWallet()
		if disk == nil {
			http.Error(w, "wallet disabled", http.StatusBadRequest)
			return
		}
		var body struct {
			Address string `json:"address"`
			Confirm string `json:"confirm"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		out, err := disk.ForgetAddress(body.Address, body.Confirm)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		invalidateWalletUtxoRows()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": out})
	})
}

func walletRPCWarmupMessage(msg string) string {
	msg = strings.ToLower(strings.TrimSpace(msg))
	if msg == "" {
		return ""
	}
	if strings.Contains(msg, "rpc not ready") ||
		strings.Contains(msg, "wallet is not implemented") ||
		strings.Contains(msg, "wallet is still starting") {
		return "Wallet is still starting. Wait a few seconds and try again."
	}
	return ""
}

func finishWalletImport(w http.ResponseWriter, cfg StartConfig, out map[string]interface{}, rescan bool, startHeight *int64) {
	if rescan && rpcInvokeOK(out) {
		start := int64(0)
		if startHeight != nil && *startHeight >= 0 {
			start = *startHeight
		}
		if err := startWalletRescanAsync(cfg, start); err != nil {
			applog.Line("wallet", "import rescan not started: "+err.Error())
		}
	}
	writeRPCBridge(w, out)
}

func rpcInvokeOK(out map[string]interface{}) bool {
	if out == nil {
		return false
	}
	if errObj, ok := out["error"].(map[string]interface{}); ok && errObj != nil {
		return false
	}
	return true
}

func writeRPCBridge(w http.ResponseWriter, out map[string]interface{}) {
	if errObj, ok := out["error"].(map[string]interface{}); ok && errObj != nil {
		msg, _ := errObj["message"].(string)
		if warm := walletRPCWarmupMessage(msg); warm != "" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": -1, "message": warm},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": errObj})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": out["result"]})
}
