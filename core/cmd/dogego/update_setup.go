// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// startSetupUpdate runs a verified DogeGo Setup silently. Setup waits for this node
// to exit (DogeGoNodeRunning mutex), replaces Program Files and starts DogeGo again.
func startSetupUpdate(setupPath string) error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("installer updates are only supported on Windows")
	}
	args := []string{"/SILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/UPDATE=1"}
	if conf := strings.TrimSpace(os.Getenv("DOGECOINCONF")); conf != "" {
		args = append(args, "/CONF="+conf)
	}
	cmd := exec.Command(setupPath, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start DogeGo Setup: %w", err)
	}
	return cmd.Process.Release()
}

// checkInstallDirWritable refuses an in-place binary swap where the user cannot
// write (deb/rpm in /usr/bin, all-users installs); the package manager owns those files.
func checkInstallDirWritable(installPath string) error {
	if installPath == "" {
		return nil
	}
	dir := filepath.Dir(installPath)
	f, err := os.CreateTemp(dir, ".dogego-update-probe-*")
	if err != nil {
		return fmt.Errorf("cannot update %s in place: the folder is not writable (installed by a package manager or for all users). Install the new release package instead", installPath)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}
