// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package extensions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"dogego/version"
)

// DefaultCatalogFolderURL is the human-friendly GitHub catalog folder (normalized to catalog.json).
const DefaultCatalogFolderURL = "https://github.com/dogego-org/dogego/tree/main/core/extensions/catalog/"

const catalogSourcesFile = "catalog_sources.json"

var githubTreePattern = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+)/tree/([^/]+)/(.*)$`)

type catalogSourcesConfig struct {
	Sources []string `json:"sources"`
}

func defaultCatalogSources() []string {
	return []string{DefaultCatalogURL}
}

func (m *Manager) catalogSourcesPath() string {
	return filepath.Join(m.rootDir, catalogSourcesFile)
}

func (m *Manager) loadCatalogSourcesLocked() {
	if m == nil {
		return
	}
	if len(m.catalogSources) > 0 {
		return
	}
	raw, err := os.ReadFile(m.catalogSourcesPath())
	if err != nil {
		m.catalogSources = defaultCatalogSources()
		return
	}
	var cfg catalogSourcesConfig
	if json.Unmarshal(raw, &cfg) != nil || len(cfg.Sources) == 0 {
		m.catalogSources = defaultCatalogSources()
		return
	}
	next := ensureOfficialCatalogPair(normalizeCatalogSourceList(cfg.Sources))
	m.catalogSources = next
	if !sameCatalogSources(cfg.Sources, next) {
		// Drop retired dogeorg and foundation URLs, and keep both official catalogs.
		_ = m.saveCatalogSourcesLocked()
	}
}

func sameCatalogSources(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m *Manager) saveCatalogSourcesLocked() error {
	cfg := catalogSourcesConfig{Sources: append([]string(nil), m.catalogSources...)}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.catalogSourcesPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.catalogSourcesPath())
}

func normalizeCatalogSourceList(in []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, u := range in {
		n, err := NormalizeCatalogSourceURL(u)
		if err != nil {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	if len(out) == 0 {
		return defaultCatalogSources()
	}
	return out
}

// NormalizeCatalogSourceURL maps GitHub folder links to raw catalog.json URLs.
func NormalizeCatalogSourceURL(u string) (string, error) {
	u = strings.TrimSpace(u)
	if u == "" {
		return "", fmt.Errorf("empty catalog url")
	}
	low := strings.ToLower(u)
	if !strings.HasPrefix(low, "https://") {
		return "", fmt.Errorf("only https catalog urls are allowed")
	}
	if m := githubTreePattern.FindStringSubmatch(u); len(m) == 5 {
		owner, repo, branch, sub := m[1], m[2], m[3], strings.TrimSuffix(m[4], "/")
		u = fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s/catalog.json", owner, repo, branch, sub)
		return canonicalCatalogURL(u), nil
	}
	u = strings.TrimSuffix(u, "/")
	if !strings.HasSuffix(strings.ToLower(u), ".json") {
		u += "/catalog.json"
	}
	return canonicalCatalogURL(u), nil
}

// canonicalCatalogURL sends retired dogego catalog hosts to dogego-org/dogego.
func canonicalCatalogURL(u string) string {
	low := strings.ToLower(strings.TrimSpace(u))
	const prefix = "https://raw.githubusercontent.com/"
	const tail = "/dogego/main/core/extensions/catalog/catalog.json"
	if strings.HasPrefix(low, prefix) && strings.HasSuffix(low, tail) {
		owner := strings.TrimSuffix(strings.TrimPrefix(low, prefix), tail)
		switch owner {
		case "qlpqlp", "dogeorg", "dogecoinfoundation", "dogego-org":
			return DefaultCatalogURL
		}
	}
	return u
}

func ensureOfficialCatalogPair(in []string) []string {
	hasOther := false
	for _, u := range in {
		if u != DefaultCatalogURL && u != FallbackCatalogURL {
			hasOther = true
			break
		}
	}
	if hasOther {
		return in
	}
	return []string{DefaultCatalogURL}
}

func selectActiveCatalogSources(ctx context.Context, sources []string) []string {
	hasOrg, hasPersonal := false, false
	for _, u := range sources {
		if u == DefaultCatalogURL {
			hasOrg = true
		}
		if u == FallbackCatalogURL {
			hasPersonal = true
		}
	}
	if !hasOrg || !hasPersonal {
		return sources
	}
	client := &http.Client{Timeout: catalogHTTPTimeout}
	keepOrg := version.PreferredRepoReady(ctx, client)
	var out []string
	for _, u := range sources {
		if u == DefaultCatalogURL && !keepOrg {
			continue
		}
		if u == FallbackCatalogURL && keepOrg {
			continue
		}
		out = append(out, u)
	}
	if len(out) == 0 {
		return sources
	}
	return out
}

// CatalogSources returns normalized catalog.json fetch URLs.
func (m *Manager) CatalogSources() []string {
	if m == nil {
		return defaultCatalogSources()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadCatalogSourcesLocked()
	return append([]string(nil), m.catalogSources...)
}

// AddCatalogSource appends a catalog source (folder or catalog.json URL).
func (m *Manager) AddCatalogSource(rawURL string) ([]string, error) {
	if m == nil {
		return nil, fmt.Errorf("extensions unwired")
	}
	n, err := NormalizeCatalogSourceURL(rawURL)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadCatalogSourcesLocked()
	for _, existing := range m.catalogSources {
		if existing == n {
			return append([]string(nil), m.catalogSources...), nil
		}
	}
	m.catalogSources = append(m.catalogSources, n)
	if err := m.saveCatalogSourcesLocked(); err != nil {
		return nil, err
	}
	return append([]string(nil), m.catalogSources...), nil
}

// RemoveCatalogSource removes a catalog source by raw or normalized URL.
func (m *Manager) RemoveCatalogSource(rawURL string) ([]string, error) {
	if m == nil {
		return nil, fmt.Errorf("extensions unwired")
	}
	n, err := NormalizeCatalogSourceURL(rawURL)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadCatalogSourcesLocked()
	var next []string
	for _, existing := range m.catalogSources {
		if existing != n {
			next = append(next, existing)
		}
	}
	if len(next) == 0 {
		next = defaultCatalogSources()
	}
	m.catalogSources = next
	if err := m.saveCatalogSourcesLocked(); err != nil {
		return nil, err
	}
	return append([]string(nil), m.catalogSources...), nil
}
