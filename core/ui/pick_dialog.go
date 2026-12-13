// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Browsers never expose absolute paths from <input type="file">, so the
// dashboard and the setup wizard ask the node to open the operating system's
// own picker and hand back the chosen path. The node runs on the same machine
// as the browser (the route is loopback-gated), so the dialog appears on the
// operator's desktop.

// pickKind selects a folder or a single existing file.
type pickKind string

const (
	pickFolder pickKind = "folder"
	pickFile   pickKind = "file"
)

// pickRequest is the JSON body of POST /api/pick.
type pickRequest struct {
	Kind  pickKind `json:"kind"`
	Title string   `json:"title,omitempty"`
	// Start is the folder the dialog opens in. The literal "datadir" resolves to
	// the node data directory when the server knows it.
	Start string `json:"start,omitempty"`
	// FilterName / FilterPattern narrow the file list (e.g. "Core wallet" / "wallet.dat;*.dat").
	FilterName    string `json:"filter_name,omitempty"`
	FilterPattern string `json:"filter_pattern,omitempty"`
}

// pickOptions is what the platform implementation receives.
type pickOptions struct {
	Kind          pickKind
	Title         string
	StartDir      string
	FilterName    string
	FilterPattern string
}

// errPickCanceled is returned when the operator closed the dialog without choosing.
var errPickCanceled = errors.New("pick: canceled")

// errPickUnsupported is returned when no native picker is available (headless
// Linux without zenity/kdialog, unsupported OS).
var errPickUnsupported = errors.New("pick: no native file dialog available on this system")

// pickDialogTimeout bounds how long one dialog may stay open before the request
// gives up (the dialog itself is closed by the implementation where possible).
const pickDialogTimeout = 10 * time.Minute

// pickMu serializes dialogs: two open pickers on one desktop are confusing and
// COM apartments on Windows must not overlap.
var pickMu sync.Mutex

// pickFocusActive, when set by a platform file, brings the dialog that is
// already open back to the front. Used when a second Browse click arrives
// while one dialog is still up, so the operator sees where it went.
var pickFocusActive func()

// registerPickRoutes installs POST /api/pick. dataDir may return "" when unknown.
func registerPickRoutes(mux *http.ServeMux, dataDir func() string) {
	mux.HandleFunc("/api/pick", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"available": pickDialogAvailable()})
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req pickRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		opts, err := pickOptionsFromRequest(req, dataDir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !pickMu.TryLock() {
			if pickFocusActive != nil {
				pickFocusActive()
			}
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "busy": true, "error": "a file dialog is already open"})
			return
		}
		defer pickMu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), pickDialogTimeout)
		defer cancel()
		path, err := pickDialogPlatform(ctx, opts)
		switch {
		case errors.Is(err, errPickCanceled):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "canceled": true})
		case errors.Is(err, errPickUnsupported):
			w.WriteHeader(http.StatusNotImplemented)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		case err != nil:
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "path": path})
		}
	})
}

func pickOptionsFromRequest(req pickRequest, dataDir func() string) (pickOptions, error) {
	kind := pickKind(strings.ToLower(strings.TrimSpace(string(req.Kind))))
	if kind != pickFolder && kind != pickFile {
		return pickOptions{}, errors.New("kind must be folder or file")
	}
	title := strings.TrimSpace(req.Title)
	if len(title) > 120 {
		title = title[:120]
	}
	if title == "" {
		if kind == pickFolder {
			title = "Choose a folder"
		} else {
			title = "Choose a file"
		}
	}
	start := strings.TrimSpace(req.Start)
	if strings.EqualFold(start, "datadir") {
		start = ""
		if dataDir != nil {
			start = strings.TrimSpace(dataDir())
		}
	}
	start = existingDirOrParent(start)
	name := strings.TrimSpace(req.FilterName)
	pattern := strings.TrimSpace(req.FilterPattern)
	if len(name) > 80 {
		name = name[:80]
	}
	if len(pattern) > 200 {
		pattern = pattern[:200]
	}
	return pickOptions{Kind: kind, Title: title, StartDir: start, FilterName: name, FilterPattern: pattern}, nil
}

// existingDirOrParent returns p when it is a directory, its parent when p is a
// file or does not exist yet but the parent does, else "".
func existingDirOrParent(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if st, err := os.Stat(p); err == nil {
		if st.IsDir() {
			return p
		}
		return filepath.Dir(p)
	}
	parent := filepath.Dir(p)
	if parent != p {
		if st, err := os.Stat(parent); err == nil && st.IsDir() {
			return parent
		}
	}
	return ""
}
