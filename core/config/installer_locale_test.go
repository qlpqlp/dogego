// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeInstallerLocale(t *testing.T) {
	cases := map[string]string{
		"en":                 "en",
		"fr":                 "fr",
		"pt-PT":              "pt-PT",
		"portuguese":         "pt-PT",
		"chinesesimplified":  "zh",
		"Japanese":           "ja",
		"de-DE":              "de",
		"nope":               "",
		"":                   "",
	}
	for in, want := range cases {
		if got := normalizeInstallerLocale(in); got != want {
			t.Fatalf("normalizeInstallerLocale(%q)=%q want %q", in, got, want)
		}
	}
}

func TestSaveInstallerLocaleRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := SaveInstallerLocale("french"); err != nil {
		t.Fatal(err)
	}
	got := InstallerLocale()
	if got != "fr" {
		t.Fatalf("InstallerLocale=%q want fr", got)
	}
	path := filepath.Join(dir, AppConfigDirName, installerLocaleFile)
	if _, err := os.Stat(path); err != nil {
		// PreferredSaveDir may use AppConfigDirName under UserConfigDir; accept either layout.
		path = filepath.Join(dir, installerLocaleFile)
		if _, err2 := os.Stat(path); err2 != nil {
			t.Fatalf("locale file missing: %v / %v", err, err2)
		}
	}
}
