// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
)

// addBrandingRoutes serves the official Dogecoin mark (same SVG as share/pixmaps/dogecoin256.svg in Core).
func addBrandingRoutes(mux *http.ServeMux) {
	serveStaticFile(mux, "/app.css", "static/app.css", "text/css; charset=utf-8")
	serveStaticFile(mux, "/app.js", "static/app.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/security.js", "static/security.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/ui-prefs.js", "static/ui-prefs.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/theme.js", "static/theme.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/section-help.js", "static/section-help.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/ui-controls.js", "static/ui-controls.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/i18n.js", "static/i18n.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/num-format.js", "static/num-format.js", "application/javascript; charset=utf-8")
	for _, lang := range []string{"en", "fr", "pt-PT", "de", "zh", "ja"} {
		serveStaticFile(mux, "/locales/"+lang+".json", "static/locales/"+lang+".json", "application/json; charset=utf-8")
	}
	serveStaticFile(mux, "/blockstep.js", "static/blockstep.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/pulse.js", "static/pulse.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/doge-wait.js", "static/doge-wait.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/tooltip.js", "static/tooltip.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/sync-dock.js", "static/sync-dock.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/tx-flight.js", "static/tx-flight.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/wallet_passphrase.js", "static/wallet_passphrase.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/wallet_2fa.js", "static/wallet_2fa.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/wallet_tools.js", "static/wallet_tools.js", "application/javascript; charset=utf-8")
	serveStaticFile(mux, "/qrcode.min.js", "static/qrcode.min.js", "application/javascript; charset=utf-8")
	svgData, err := fs.ReadFile(static, "static/dogecoin.svg")
	if err != nil {
		return
	}
	mux.HandleFunc("/dogecoin.svg", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(svgData)
	})
	serveStaticFile(mux, "/dogecoin_testnet.svg", "static/dogecoin_testnet.svg", "image/svg+xml; charset=utf-8")
	// Tab icon (Core uses .ico; we ship the same artwork as SVG for broad browser support).
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/dogecoin.svg", http.StatusTemporaryRedirect)
	})
}

func serveStaticFile(mux *http.ServeMux, route, path, contentType string) {
	data, err := fs.ReadFile(static, path)
	if err != nil {
		return
	}
	asset := newStaticAsset(data, contentType)
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(path, ".svg") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else if r.URL.Query().Get("v") != "" {
			// Versioned by cache-buster in index.html: safe to keep for a long
			// time. A new build changes the query string, so there is no
			// stale-content risk and navigation never re-downloads the bundle.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			// Unversioned: always revalidate, but the ETag makes that a 304.
			w.Header().Set("Cache-Control", "no-cache")
		}
		asset.serve(w, r)
	})
}

// staticAsset is an embedded file prepared once at startup: content hash for
// conditional requests and a pre-compressed body so the ~1 MB dashboard bundle
// (app.js + app.css + index.html) is not re-sent in full on every navigation.
type staticAsset struct {
	raw         []byte
	gz          []byte
	etag        string
	contentType string
}

func newStaticAsset(data []byte, contentType string) *staticAsset {
	sum := sha256.Sum256(data)
	a := &staticAsset{raw: data, contentType: contentType, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
	// Only compress text-like payloads that are big enough to matter.
	if len(data) >= 1024 && !strings.HasPrefix(contentType, "image/") {
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err == nil {
			if _, err := zw.Write(data); err == nil && zw.Close() == nil && buf.Len() < len(data) {
				a.gz = buf.Bytes()
			}
		}
	}
	return a
}

// serve writes the asset honoring If-None-Match and Accept-Encoding. Callers
// set Cache-Control; everything else (ETag, Vary, Content-Type, 304) is here.
func (a *staticAsset) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("ETag", a.etag)
	h.Set("Vary", "Accept-Encoding")
	h.Set("Content-Type", a.contentType)
	if match := r.Header.Get("If-None-Match"); match != "" && etagMatches(match, a.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := a.raw
	if a.gz != nil && acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		body = a.gz
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(body)
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc := strings.TrimSpace(part)
		if i := strings.IndexByte(enc, ';'); i >= 0 {
			enc = strings.TrimSpace(enc[:i])
		}
		if enc == "gzip" || enc == "*" {
			return true
		}
	}
	return false
}

func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		tag := strings.TrimSpace(part)
		tag = strings.TrimPrefix(tag, "W/")
		if tag == "*" || tag == etag {
			return true
		}
	}
	return false
}
