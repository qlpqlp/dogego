// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"net/http"

	"dogego/config"
)

// registerUILocaleHintRoute exposes the Windows Setup language choice to i18n.js
// before localStorage has a preference. No auth: the value is only a UI hint.
func registerUILocaleHintRoute(mux *http.ServeMux) {
	mux.HandleFunc("/api/ui-locale-hint", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		out := map[string]string{}
		if loc := config.InstallerLocale(); loc != "" {
			out["locale"] = loc
		}
		_ = json.NewEncoder(w).Encode(out)
	})
}
