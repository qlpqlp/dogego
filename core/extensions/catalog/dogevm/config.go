// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dogevm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"dogego/extensions/catalog/dogevm/metalapi"
)

const defaultPollSeconds = 20

// Config is persisted under the extension data dir.
type Config struct {
	APIBaseURL     string `json:"api_base_url"`
	PollSeconds    int    `json:"poll_seconds"`
	MetricsEnabled bool   `json:"metrics_enabled"`
	LinkedAddress  string `json:"linked_address,omitempty"` // last known core/VM address
}

func defaultConfig() Config {
	return Config{
		APIBaseURL:     metalapi.DefaultBaseURL,
		PollSeconds:    defaultPollSeconds,
		MetricsEnabled: true,
	}
}

type configStore struct {
	mu   sync.Mutex
	path string
	cfg  Config
}

func loadConfig(dataDir string) *configStore {
	s := &configStore{
		path: filepath.Join(strings.TrimSpace(dataDir), "config.json"),
		cfg:  defaultConfig(),
	}
	raw, err := os.ReadFile(s.path)
	if err == nil {
		var c Config
		if json.Unmarshal(raw, &c) == nil {
			if strings.TrimSpace(c.APIBaseURL) == "" {
				c.APIBaseURL = metalapi.DefaultBaseURL
			}
			if c.PollSeconds < 5 {
				c.PollSeconds = defaultPollSeconds
			}
			s.cfg = c
		}
	}
	return s
}

func (s *configStore) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *configStore) Set(cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = metalapi.DefaultBaseURL
	}
	if cfg.PollSeconds < 5 {
		cfg.PollSeconds = defaultPollSeconds
	}
	s.cfg = cfg
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
