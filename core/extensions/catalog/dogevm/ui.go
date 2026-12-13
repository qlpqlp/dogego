// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dogevm

import (
	"fmt"
	"strconv"
	"strings"
)

// BuildUI returns host-rendered workspace JSON for the DogeGo Extensions panel.
func BuildUI(snap map[string]interface{}) map[string]interface{} {
	cfg, _ := snap["config"].(Config)
	addr, _ := snap["wallet_address"].(string)
	unlocked, _ := snap["wallet_unlocked"].(bool)
	exists, _ := snap["wallet_exists"].(bool)
	vmH, _ := asInt(snap["vm_height"])
	dogeH, _ := asInt(snap["doge_height"])
	finality, _ := asInt(snap["finality_ms"])

	tone := "warn"
	state := "Setup"
	if unlocked {
		tone = "ok"
		state = "Unlocked"
	} else if exists {
		tone = "warn"
		state = "Locked"
	}

	api := strings.TrimSpace(cfg.APIBaseURL)
	if api == "" {
		api = "https://metaldoge.com"
	}

	recvURI := ""
	if addr != "" {
		recvURI = mustURI(SchemeDogecoinVM, addr, "", "", "")
	}

	return map[string]interface{}{
		"panel_title":          "DogeVM",
		"subtitle":             "DogecoinVM on Metalicus. ~300x faster confirmations. Bridge DOGE in and out via DogeGo",
		"layout":               "workspace",
		"hide_results_console": true,
		"hide_command_picker":  true,
		"refresh_seconds":      refreshEvery(cfg),
		"status_chips": []map[string]interface{}{
			{"id": "wallet", "label": "Wallet", "value": state, "tone": tone, "icon": "account_balance_wallet"},
			{"id": "vm", "label": "VM tip", "value": fmt.Sprintf("%d", vmH), "tone": "neutral", "icon": "bolt"},
			{"id": "doge", "label": "Doge tip", "value": fmt.Sprintf("%d", dogeH), "tone": "neutral", "icon": "pets"},
			{"id": "fin", "label": "Finality", "value": finalityLabel(finality), "tone": "ok", "icon": "speed"},
		},
		"nav": []map[string]interface{}{
			{"id": "home", "label": "Home", "icon": "home"},
			{"id": "wallet", "label": "Wallet", "icon": "account_balance_wallet"},
			{"id": "bridge", "label": "Bridge", "icon": "swap_horiz"},
			{"id": "activity", "label": "Activity", "icon": "receipt_long"},
			{"id": "pay", "label": "Pay", "icon": "qr_code_2"},
			{"id": "settings", "label": "Settings", "icon": "tune"},
		},
		"sections": map[string]interface{}{
			"home": map[string]interface{}{
				"title": "Overview",
				"lead":  "Three steps: unlock DogeGo and create one address, send DOGE to DogecoinVM, then watch both sides here. This does not change Dogecoin.",
				"widgets": []map[string]interface{}{
					{"type": "stats", "items": []map[string]interface{}{
						{"label": "DogecoinVM height", "value": fmt.Sprintf("%d", vmH), "icon": "bolt"},
						{"label": "Dogecoin height", "value": fmt.Sprintf("%d", dogeH), "icon": "pets"},
						{"label": "Median finality", "value": finalityLabel(finality), "icon": "speed"},
						{"label": "VM balance", "value": dashAmount(snap, "vm_confirmed"), "icon": "savings"},
						{"label": "VM pending", "value": dashAmount(snap, "vm_pending"), "icon": "hourglass_top"},
						{"label": "Doge balance", "value": dashAmount(snap, "doge_confirmed"), "icon": "pets"},
						{"label": "Doge pending", "value": dashAmount(snap, "doge_pending"), "icon": "hourglass_top"},
						{"label": "Address", "value": shortAddr(addr), "icon": "tag"},
					}},
					{"type": "metric_chart", "title": "How fast a payment finishes", "chart": "bar", "lead": "Lower is faster. Dogecoin headers are about 60 seconds. DogecoinVM is the live median.",
						"labels": []string{"DogecoinVM", "Dogecoin"},
						"series": []map[string]interface{}{
							{"label": "milliseconds", "data": []int{finalityOr(finality), 60000}, "color": "#c2a633"},
						},
					},
					{"type": "metric_chart", "title": "Coins on each side", "chart": "bar", "lead": "Confirmed and still waiting. The same address has a DogecoinVM balance and a Dogecoin balance.",
						"labels": []string{"VM confirmed", "VM pending", "Doge confirmed", "Doge pending"},
						"series": []map[string]interface{}{
							{"label": "DOGE", "data": []float64{
								amountFloat(snap, "vm_confirmed"),
								amountFloat(snap, "vm_pending"),
								amountFloat(snap, "doge_confirmed"),
								amountFloat(snap, "doge_pending"),
							}, "color": "#16a34a"},
						},
					},
					{"type": "callout", "tone": "ok", "icon": "looks_one", "title": "1. Create one address", "body": "Unlock your DogeGo wallet. DogeGo creates a new address, notes this extension's name and id in the address book, and gives this extension only that key."},
					{"type": "callout", "tone": "neutral", "icon": "looks_two", "title": "2. Send DOGE across", "body": "Deposit moves DOGE from DogeGo onto DogecoinVM. Withdraw moves it back. Same address, two balances."},
					{"type": "callout", "tone": "neutral", "icon": "looks_3", "title": "3. Watch activity", "body": "Activity lists coins moving on DogecoinVM, on Dogecoin, and across the bridge, with confirmation counts."},
					{
						"type": "callout", "tone": "neutral", "icon": "link",
						"title": "API", "body": api,
					},
					{
						"type": "callout", "tone": "ok", "icon": "info",
						"title": "DIP-21 (extension only)",
						"body":  "Receive QRs and pay links for DogecoinVM use dogecoinvm:… . Dogecoin L1 in DogeGo keeps dogecoin:… . Never strip dogecoinvm: to pay L1.",
					},
					{
						"type": "links", "title": "Learn",
						"items": []map[string]interface{}{
							{"label": "metaldoge.com", "url": "https://metaldoge.com"},
							{"label": "Developer API", "url": "https://metaldoge.com/developers"},
							{"label": "Terms", "url": "https://metaldoge.com/terms"},
						},
					},
				},
				"quick_actions": []map[string]interface{}{
					{"id": "refresh", "label": "Refresh", "method": "info", "icon": "refresh"},
					{"id": "status", "label": "Probe status", "method": "status", "icon": "bolt"},
				},
			},
			"wallet": map[string]interface{}{
				"title": "Wallet",
				"lead":  "DogeGo must be unlocked. This creates one new address and stores only that key here. Other addresses in your wallet stay private.",
				"widgets": []map[string]interface{}{
					{
						"type": "callout", "tone": tone, "icon": "account_balance_wallet",
						"title": "This extension's address",
						"body":  walletBody(exists, unlocked, addr, recvURI),
					},
				},
				"tools": []map[string]interface{}{
					{
						"id": "link", "label": "1. Create address from DogeGo", "icon": "key", "method": "linkfromdogego", "params_as": "object", "refresh_ui": true,
						"hint":      "Uses your DogeGo wallet passphrase. The address book will say DogeVM (DogecoinVM) (dogego.dogevm).",
						"run_label": "Unlock and create",
						"fields": []map[string]interface{}{
							{"name": "passphrase", "label": "DogeGo wallet passphrase", "type": "password", "required": true},
						},
					},
					{
						"id": "unlock", "label": "2. Unlock DogecoinVM session", "icon": "lock_open", "method": "unlock", "params_as": "object", "refresh_ui": true,
						"collapsed": true, "run_label": "Unlock",
						"fields": []map[string]interface{}{
							{"name": "passphrase", "label": "Same passphrase", "type": "password", "required": true},
						},
					},
				},
				"quick_actions": []map[string]interface{}{
					{"id": "balances", "label": "Refresh balances", "method": "balances", "icon": "savings"},
					{"id": "lock", "label": "Lock", "method": "lock", "icon": "lock", "refresh_ui": true},
				},
			},
			"activity": map[string]interface{}{
				"title": "Activity",
				"lead":  "Live movements on DogecoinVM, on Dogecoin, and across the bridge.",
				"widgets": []map[string]interface{}{
					{"type": "table", "title": "DogecoinVM", "search_placeholder": "Search VM transactions", "empty_label": "No DogecoinVM movements yet.",
						"columns": []map[string]interface{}{
							{"key": "direction", "label": "In / out"},
							{"key": "net", "label": "Amount"},
							{"key": "confirmations", "label": "Confirmations"},
							{"key": "when", "label": "When"},
							{"key": "txid", "label": "Transaction", "mono": true},
						},
						"rows": rowsOf(snap, "vm_history"),
					},
					{"type": "table", "title": "Dogecoin", "search_placeholder": "Search Dogecoin transactions", "empty_label": "No Dogecoin movements for this address yet.",
						"columns": []map[string]interface{}{
							{"key": "direction", "label": "In / out"},
							{"key": "net", "label": "Amount"},
							{"key": "confirmations", "label": "Confirmations"},
							{"key": "when", "label": "When"},
							{"key": "txid", "label": "Transaction", "mono": true},
						},
						"rows": rowsOf(snap, "doge_history"),
					},
					{"type": "table", "title": "Bridge", "search_placeholder": "Search bridge", "empty_label": "No coins moving between DogecoinVM and Dogecoin yet.",
						"columns": []map[string]interface{}{
							{"key": "type", "label": "Move"},
							{"key": "status", "label": "State"},
							{"key": "when", "label": "When"},
							{"key": "amount", "label": "Amount"},
							{"key": "dogecoinvm", "label": "DogecoinVM tx", "mono": true},
							{"key": "dogecoin", "label": "Dogecoin tx", "mono": true},
						},
						"rows": rowsOf(snap, "bridge_rows"),
					},
				},
				"quick_actions": []map[string]interface{}{
					{"id": "refresh", "label": "Refresh", "method": "info", "icon": "refresh"},
				},
			},
			"bridge": map[string]interface{}{
				"title": "Bridge",
				"lead":  "Deposit: DogeGo pays a verified personal P2SH on Dogecoin L1. Withdraw: DogecoinVM DVMO payout back to your D address.",
				"tools": []map[string]interface{}{
					{
						"id": "deposit", "label": "Deposit: DogeGo to DogecoinVM", "icon": "south", "method": "deposit", "params_as": "object", "refresh_ui": true,
						"run_label": "Deposit",
						"fields": []map[string]interface{}{
							{"name": "amount", "label": "Amount (DOGE)", "type": "text", "required": true},
							{"name": "preview", "label": "Preview only", "type": "checkbox"},
						},
					},
					{
						"id": "withdraw", "label": "Withdraw: DogecoinVM to DogeGo", "icon": "north", "method": "withdraw", "params_as": "object", "refresh_ui": true,
						"run_label": "Withdraw",
						"fields": []map[string]interface{}{
							{"name": "amount", "label": "Amount (DOGE)", "type": "text", "required": true},
							{"name": "to", "label": "Dogecoin payout address (blank uses this address)", "type": "text"},
							{"name": "preview", "label": "Preview only", "type": "checkbox"},
						},
					},
				},
				"quick_actions": []map[string]interface{}{
					{"id": "depaddr", "label": "Deposit address", "method": "depositaddress", "icon": "qr_code_2"},
				},
			},
			"pay": map[string]interface{}{
				"title": "Pay / QR (DIP-21)",
				"lead":  "Payment links for DogecoinVM. A dogecoinvm: link pays DogecoinVM, not Dogecoin.",
				"tools": []map[string]interface{}{
					{
						"id": "makeuri", "label": "Make a payment link", "icon": "qr_code_2", "method": "makepaymenturi", "params_as": "object",
						"run_label": "Build link",
						"fields": []map[string]interface{}{
							{"name": "address", "label": "Address", "type": "text", "required": true},
							{"name": "amount", "label": "Amount DOGE", "type": "text"},
							{"name": "label", "label": "Label", "type": "text"},
							{"name": "message", "label": "Message", "type": "text"},
						},
					},
					{
						"id": "vmsend", "label": "Send on DogecoinVM", "icon": "send", "method": "vmsend", "params_as": "object", "refresh_ui": true,
						"run_label": "Send",
						"fields": []map[string]interface{}{
							{"name": "to", "label": "To", "type": "text", "required": true},
							{"name": "amount", "label": "Amount DOGE", "type": "text", "required": true},
						},
					},
				},
			},
			"settings": map[string]interface{}{
				"title": "Settings",
				"lead":  "Point at metaldoge.com, or your own API mirror.",
				"tools": []map[string]interface{}{
					{
						"id": "cfg", "label": "Connection", "icon": "tune", "method": "setconfig", "params_as": "object", "refresh_ui": true,
						"run_label": "Save",
						"fields": []map[string]interface{}{
							{"name": "api_base_url", "label": "API base URL", "type": "text", "default": api},
							{"name": "poll_seconds", "label": "Refresh every (seconds)", "type": "number", "default": cfg.PollSeconds},
							{"name": "metrics_enabled", "label": "Keep the dashboard updating", "type": "checkbox", "default": cfg.MetricsEnabled},
						},
					},
				},
			},
		},
	}
}

func refreshEvery(cfg Config) int {
	if !cfg.MetricsEnabled {
		return 0
	}
	if cfg.PollSeconds < 5 {
		return 20
	}
	return cfg.PollSeconds
}

func amountFloat(snap map[string]interface{}, key string) float64 {
	raw, _ := snap[key].(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	raw = strings.TrimPrefix(raw, "+")
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0
	}
	n, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	return n
}

func finalityLabel(ms int) string {
	if ms <= 0 {
		return "-"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

func shortAddr(a string) string {
	a = strings.TrimSpace(a)
	if len(a) < 12 {
		if a == "" {
			return "(none)"
		}
		return a
	}
	return a[:6] + "…" + a[len(a)-4:]
}

func dashAmount(snap map[string]interface{}, key string) string {
	v, _ := snap[key].(string)
	v = strings.TrimSpace(v)
	if v == "" {
		return "-"
	}
	return v
}

func finalityOr(ms int) int {
	if ms < 0 {
		return 0
	}
	return ms
}

func rowsOf(snap map[string]interface{}, key string) []map[string]interface{} {
	rows, _ := snap[key].([]map[string]interface{})
	if rows == nil {
		return []map[string]interface{}{}
	}
	return rows
}

func walletBody(exists, unlocked bool, addr, uri string) string {
	if !exists {
		return "No DogecoinVM address yet. Use step 1 to unlock DogeGo and create one. The address book will note that it belongs to this extension."
	}
	state := "locked"
	if unlocked {
		state = "unlocked"
	}
	body := "Address " + addr + " (" + state + ")."
	if uri != "" {
		body += " Receive URI: " + uri
	}
	return body
}
