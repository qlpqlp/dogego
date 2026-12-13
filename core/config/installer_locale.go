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

// installerLocaleFile records the UI language chosen in the Windows Setup language
// dialog, before the browser localStorage preference exists. The dashboard and
// setup wizard read it once as a hint (localStorage always wins after that).
const installerLocaleFile = "installer-locale"

var installerLocaleCodes = map[string]struct{}{
	"en": {}, "fr": {}, "pt-PT": {}, "de": {}, "zh": {}, "ja": {},
}

func installerLocalePath() (string, error) {
	dir, err := PreferredSaveDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, installerLocaleFile), nil
}

// SaveInstallerLocale stores a DogeGo UI locale code from the Windows installer.
func SaveInstallerLocale(code string) error {
	code = normalizeInstallerLocale(code)
	if code == "" {
		return nil
	}
	path, err := installerLocalePath()
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(code+"\n"), 0o600)
}

// InstallerLocale returns the Setup language choice, or "" when none was recorded.
func InstallerLocale() string {
	path, err := installerLocalePath()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return normalizeInstallerLocale(string(b))
}

func normalizeInstallerLocale(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	if _, ok := installerLocaleCodes[code]; ok {
		return code
	}
	switch strings.ToLower(code) {
	case "english", "en-us", "en-gb":
		return "en"
	case "french", "fr-fr", "fr-ca":
		return "fr"
	case "german", "de-de", "de-at", "de-ch":
		return "de"
	case "portuguese", "pt", "pt-pt":
		return "pt-PT"
	case "japanese", "ja-jp":
		return "ja"
	case "chinesesimplified", "chinese", "zh-cn", "zh-hans":
		return "zh"
	}
	return ""
}
