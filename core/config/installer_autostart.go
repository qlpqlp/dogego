// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package config

import (
	"os"
	"path/filepath"
	"strings"
)

// installerAutostartFile records the sign-in choice made in an OS installer before
// dogecoinconf.json exists. The setup wizard applies it and then removes the file.
const installerAutostartFile = "installer-autostart"

func installerAutostartPath() (string, error) {
	dir, err := PreferredSaveDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, installerAutostartFile), nil
}

// SaveInstallerAutostart stores "login" or "disable" for the setup wizard.
func SaveInstallerAutostart(value string) error {
	value = strings.ToLower(strings.TrimSpace(value))
	if value != "login" && value != "disable" {
		value = "disable"
	}
	path, err := installerAutostartPath()
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(value+"\n"), 0o600)
}

// InstallerAutostart returns the installer's choice ("login", "disable") or "" when none was recorded.
func InstallerAutostart() string {
	path, err := installerAutostartPath()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	switch v := strings.ToLower(strings.TrimSpace(string(b))); v {
	case "login", "disable":
		return v
	}
	return ""
}

// ClearInstallerAutostart removes the recorded installer choice once the wizard saved a config.
func ClearInstallerAutostart() {
	if path, err := installerAutostartPath(); err == nil {
		_ = os.Remove(path)
	}
}
