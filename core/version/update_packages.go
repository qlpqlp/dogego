// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package version

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Release pages carry raw binaries (dogego-<os>-<arch>[.exe]) next to installers and
// packages. Self-update replaces the running binary, so it must never pick a package.
var packageAssetSuffixes = []string{
	".deb", ".rpm", ".appimage", ".dmg", ".pkg", ".msi",
	".zip", ".tar.gz", ".tgz", ".json", ".txt", ".sig", ".asc",
}

func isPackageAssetName(lname string) bool {
	if strings.Contains(lname, "setup") {
		return true
	}
	for _, s := range packageAssetSuffixes {
		if strings.HasSuffix(lname, s) {
			return true
		}
	}
	return false
}

// InstalledBySetup reports a Windows install made by DogeGo Setup (Inno Setup
// uninstaller next to dogego.exe). Program Files is not user-writable, so such
// installs update by running the new Setup instead of replacing the binary.
func InstalledBySetup() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(filepath.Dir(exe), "unins000.exe"))
	return err == nil
}

// IsSetupInstaller reports whether path names a downloaded DogeGo Setup installer.
func IsSetupInstaller(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return strings.Contains(name, "setup") && strings.HasSuffix(name, ".exe")
}

func pickSetupAsset(rel ghRelease) (name, url string) {
	archAliases := []string{runtime.GOARCH}
	if runtime.GOARCH == "amd64" {
		archAliases = append(archAliases, "x64", "x86_64")
	}
	if runtime.GOARCH == "arm64" {
		archAliases = append(archAliases, "aarch64")
	}
	for _, a := range rel.Assets {
		aname := strings.TrimSpace(a.Name)
		lname := strings.ToLower(aname)
		if a.BrowserDownloadURL == "" || !strings.Contains(lname, "dogego") || !IsSetupInstaller(lname) {
			continue
		}
		for _, alias := range archAliases {
			if strings.Contains(lname, alias) {
				return aname, a.BrowserDownloadURL
			}
		}
	}
	return "", ""
}
