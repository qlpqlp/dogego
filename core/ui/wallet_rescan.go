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
	"sync"

	"dogego/applog"
	"dogego/ui/websecurity"
	"dogego/wallet"
)

// errWalletRescanBusy is returned when a history scan is already running.
// The HTTP handler answers 200 so a second browser window does not log a failed request.
var errWalletRescanBusy = errors.New("wallet rescan already in progress")

var walletRescanHTTP struct {
	mu    sync.Mutex
	busy  bool
	start int64
	err   string
}

func attachWalletRescanStatus(out map[string]any, cfg StartConfig) {
	attachWalletRescanStatusCore(out, cfg, true)
}

// attachWalletRescanStatusLight updates index/progress fields for the IBD live overlay
// without ListScannedTx or getwalletinfo (too heavy for the 750ms path).
func attachWalletRescanStatusLight(out map[string]any, cfg StartConfig) {
	attachWalletRescanStatusCore(out, cfg, false)
}

// walletRescanRunningFrom is the start height of the rescan in flight, or -1.
func walletRescanRunningFrom() int64 {
	walletRescanHTTP.mu.Lock()
	defer walletRescanHTTP.mu.Unlock()
	if !walletRescanHTTP.busy {
		return -1
	}
	return walletRescanHTTP.start
}

// walletScanProgressPct measures a rescan over its own range. Counted from
// genesis, a rescan of the last 140k blocks read 98% before it had started.
func walletScanProgressPct(indexed, tip, rescanFrom int64) float64 {
	base := int64(0)
	if rescanFrom > 0 && rescanFrom <= tip && indexed >= rescanFrom-1 {
		base = rescanFrom
	}
	pct := float64(indexed+1-base) / float64(tip+1-base) * 100
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func attachWalletRescanStatusCore(out map[string]any, cfg StartConfig, heavy bool) {
	if out == nil || cfg.ActiveWallet() == nil {
		return
	}
	maxH := cfg.ActiveWallet().MaxScannedBlockHeight()
	out["wallet_index_height"] = maxH
	utxoTip := int64(-1)
	if utxo := utxoCacheLive(cfg); utxo != nil {
		utxoTip = utxo.TipHeight()
	}
	if utxoTip >= 0 {
		out["chain_active_height"] = utxoTip
	}
	// History scan indexes stored bodies; progress targets contiguous tip (not UTXO tip).
	scanTip := contiguousHeightForAPI(cfg)
	if scanTip < 0 {
		scanTip = utxoTip
	}
	if scanTip >= 0 {
		if maxH < scanTip {
			out["needs_rescan"] = true
			if maxH < 0 {
				out["rescan_from_height"] = int64(0)
			} else {
				out["rescan_from_height"] = maxH + 1
			}
		} else {
			delete(out, "needs_rescan")
			delete(out, "rescan_from_height")
		}
		if maxH >= 0 {
			out["wallet_scan_index_ok"] = maxH >= scanTip
			out["dogego_wallet_scan_progress"] = walletScanProgressPct(maxH, scanTip, walletRescanRunningFrom())
		} else {
			out["dogego_wallet_scan_progress"] = 0.0
			out["wallet_scan_index_ok"] = false
		}
	}
	if cfg.WalletScanning != nil {
		if cfg.WalletScanning() {
			out["scanning"] = true
		} else {
			delete(out, "scanning")
		}
	}
	if !heavy {
		// Heavy summary can latch ibd_active because chainActive lags; bodies at tip
		// means history catch-up is allowed to run (do not keep a stale defer).
		tip, _ := intFromAny(out["tip_height"])
		cont, _ := intFromAny(out["contiguous_raw_height"])
		if tip >= 0 && cont >= 0 && cont >= tip {
			if reason, _ := out["wallet_history_defer_reason"].(string); reason == "ibd_active" {
				delete(out, "wallet_history_defer_reason")
				delete(out, "wallet_history_deferred")
			}
		}
		return
	}
	if walletHasReceiveHistory(cfg.ActiveWallet()) {
		out["wallet_history_fast_path"] = true
	} else {
		out["wallet_listtransactions_utxo_walk"] = true
	}
	// getwalletinfo walks chainstate; skip during IBD / large connect lag so /api/wallet
	// stays responsive (Receive QR comes from summary + this envelope's address fields).
	if cfg.RPCInvoke != nil && !skipWalletInfoRPC(cfg) {
		res := cfg.RPCInvoke("getwalletinfo", nil)
		if info, ok := res["result"].(map[string]interface{}); ok {
			if _, ok := info["scanning"]; ok {
				out["scanning"] = true
			}
			if pending, ok := info["dogego_wallet_listtransactions_scan_pending"].(bool); ok && pending {
				out["wallet_listtransactions_scan_pending"] = true
			}
		}
	}
	walletRescanHTTP.mu.Lock()
	if walletRescanHTTP.busy {
		out["scanning"] = true
		out["rescan_start_height"] = walletRescanHTTP.start
	}
	if walletRescanHTTP.err != "" && !walletRescanHTTP.busy {
		out["rescan_error"] = walletRescanHTTP.err
	}
	walletRescanHTTP.mu.Unlock()
	if out["scanning"] == true && out["wallet_listtransactions_utxo_walk"] == true {
		out["wallet_listtransactions_scan_pending"] = true
	}
}

func walletHasReceiveHistory(w *wallet.Disk) bool {
	if w == nil {
		return false
	}
	for _, r := range w.ListScannedTx() {
		if r.Category == "receive" {
			return true
		}
	}
	return false
}

func registerWalletRescanRoute(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate) {
	mux.HandleFunc("/api/wallet/rescan", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if cfg.ActiveWallet() == nil || cfg.RPCInvoke == nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "wallet or RPC not ready"})
			return
		}
		switch r.Method {
		case http.MethodPost:
			handleWalletRescanPOST(w, r, cfg)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}

func handleWalletRescanPOST(w http.ResponseWriter, r *http.Request, cfg StartConfig) {
	var body struct {
		Full        *bool  `json:"full"`
		StartHeight *int64 `json:"start_height"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	start := walletRescanStartHeight(cfg, body.Full, body.StartHeight)
	if err := startWalletRescanAsync(cfg, start); err != nil {
		if errors.Is(err, errWalletRescanBusy) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":              true,
				"already_running": true,
				"start_height":    walletRescanHTTPStart(),
			})
			return
		}
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":           true,
		"started":      true,
		"start_height": start,
	})
}

// startWalletRescanAsync scans stored blocks on a background goroutine.
// Callers return immediately so an import request is not held for the whole chain.
func startWalletRescanAsync(cfg StartConfig, start int64) error {
	if cfg.RPCInvoke == nil {
		return fmt.Errorf("wallet or RPC not ready")
	}
	if cfg.WalletScanning != nil && cfg.WalletScanning() {
		return errWalletRescanBusy
	}
	if start < 0 {
		start = 0
	}
	if !claimWalletRescan(start) {
		return errWalletRescanBusy
	}
	params := []json.RawMessage{json.RawMessage("null")}
	if start > 0 {
		b, _ := json.Marshal(start)
		params = []json.RawMessage{b}
	}
	go func() {
		defer setWalletRescanHTTPBusy(false)
		applog.Line("wallet", fmt.Sprintf("rescan requested from block %d", start))
		res := cfg.RPCInvoke("rescan", params)
		if msg, code := rpcResultErr(res); code != 0 {
			setWalletRescanHTTPError(msg)
			applog.Line("wallet", "rescan failed: "+msg)
			return
		}
		setWalletRescanHTTPError("")
		applog.Line("wallet", fmt.Sprintf("rescan from block %d finished", start))
	}()
	return nil
}

func walletRescanStartHeight(cfg StartConfig, full *bool, explicit *int64) int64 {
	if explicit != nil && *explicit >= 0 {
		return *explicit
	}
	if full != nil && *full {
		return 0
	}
	if cfg.ActiveWallet() != nil {
		maxH := cfg.ActiveWallet().MaxScannedBlockHeight()
		if maxH >= 0 {
			return maxH + 1
		}
	}
	return 0
}

func walletRescanBusy(cfg StartConfig) bool {
	if cfg.WalletScanning != nil && cfg.WalletScanning() {
		return true
	}
	walletRescanHTTP.mu.Lock()
	defer walletRescanHTTP.mu.Unlock()
	return walletRescanHTTP.busy
}

func claimWalletRescan(start int64) bool {
	walletRescanHTTP.mu.Lock()
	defer walletRescanHTTP.mu.Unlock()
	if walletRescanHTTP.busy {
		return false
	}
	walletRescanHTTP.busy = true
	walletRescanHTTP.start = start
	walletRescanHTTP.err = ""
	return true
}

func walletRescanHTTPStart() int64 {
	walletRescanHTTP.mu.Lock()
	defer walletRescanHTTP.mu.Unlock()
	return walletRescanHTTP.start
}

func setWalletRescanHTTPBusy(on bool) {
	walletRescanHTTP.mu.Lock()
	walletRescanHTTP.busy = on
	if on {
		walletRescanHTTP.err = ""
	}
	walletRescanHTTP.mu.Unlock()
}

func setWalletRescanHTTPError(msg string) {
	walletRescanHTTP.mu.Lock()
	walletRescanHTTP.err = msg
	walletRescanHTTP.mu.Unlock()
}
