//go:build !windows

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
	"syscall"
)

func spawnReplacementNode(parentPID int) error {
	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	}
	return spawnReplacementFrom(exePath, parentPID, "")
}

func spawnReplacementFrom(exePath string, parentPID int, replaceTarget string) error {
	if abs, err := filepath.Abs(exePath); err == nil {
		exePath = abs
	}
	args := buildApplyChildArgs(parentPID, replaceTarget)
	cmd := exec.Command(exePath, args...)
	cmd.Stdin = nil
	restartLog := openRestartLog(args)
	if restartLog != nil {
		defer restartLog.Close()
		cmd.Stdout = restartLog
		cmd.Stderr = restartLog
	}
	cmd.Env = os.Environ()
	if wd, err := os.Getwd(); err == nil && wd != "" {
		cmd.Dir = wd
	}
	// New session so the child survives when the parent process group exits.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn: %w", err)
	}
	return cmd.Process.Release()
}
