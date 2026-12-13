// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"dogego/rpc"
	"dogego/ui/websecurity"
	"dogego/wallet"
)

func registerWalletContactRoutes(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate) {
	mux.HandleFunc("/api/wallet/validate-address", func(w http.ResponseWriter, r *http.Request) {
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
		addr := strings.TrimSpace(r.URL.Query().Get("address"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		vis, _, _ := rpc.ValidateAddressString(cfg.Network, addr)
		if vis == nil {
			vis = map[string]interface{}{"isvalid": false}
		}
		_ = json.NewEncoder(w).Encode(vis)
	})

	mux.HandleFunc("/api/wallet/contacts", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !requireWalletRead(w, r) {
			return
		}
		disk := cfg.ActiveWallet()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch r.Method {
		case http.MethodGet:
			// The address book is polled while the UI is opening. A wallet that is
			// not attached yet is an empty book, not a failed request.
			if disk == nil {
				_ = json.NewEncoder(w).Encode([]wallet.SendContact{})
				return
			}
			rows := disk.ListSendContacts()
			if rows == nil {
				rows = []wallet.SendContact{}
			}
			_ = json.NewEncoder(w).Encode(rows)
		case http.MethodPost:
			if disk == nil {
				http.Error(w, "wallet disabled", http.StatusBadRequest)
				return
			}
			if !isLoopback(r) {
				http.Error(w, "forbidden", http.StatusForbidden)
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
			label := strings.TrimSpace(body.Label)
			if utf8.RuneCountInString(label) > 64 {
				http.Error(w, "name is too long", http.StatusBadRequest)
				return
			}
			vis, _, _ := rpc.ValidateAddressString(cfg.Network, addr)
			if ok, _ := vis["isvalid"].(bool); !ok {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":   "Invalid Dogecoin address",
					"isvalid": false,
				})
				return
			}
			if err := disk.SetSendContact(addr, label); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
