//go:build windows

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

// CREATE_NO_WINDOW alone (do not combine with DETACHED_PROCESS - that combo is
// invalid on Windows and can leave a child that never stays running).
const (
	createNoWindow         = 0x08000000
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
)

func spawnRestartChild(exePath string, args []string) error {
	abs, err := filepath.Abs(exePath)
	if err == nil {
		exePath = abs
	}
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
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNoWindow | createNewProcessGroup | createBreakawayFromJob,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		// Retry without BREAKAWAY (some hosts reject it when not in a job).
		cmd2 := exec.Command(exePath, args...)
		cmd2.Stdin = nil
		if restartLog != nil {
			cmd2.Stdout = restartLog
			cmd2.Stderr = restartLog
		}
		cmd2.Env = os.Environ()
		cmd2.Dir = cmd.Dir
		cmd2.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: createNoWindow | createNewProcessGroup,
			HideWindow:    true,
		}
		if err2 := cmd2.Start(); err2 != nil {
			return err2
		}
		return cmd2.Process.Release()
	}
	return cmd.Process.Release()
}

func spawnReplacementNode(parentPID int) error {
	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	}
	return spawnReplacementFrom(exePath, parentPID, "")
}

func spawnReplacementFrom(exePath string, parentPID int, replaceTarget string) error {
	args := buildApplyChildArgs(parentPID, replaceTarget)
	if err := spawnRestartChild(exePath, args); err != nil {
		return fmt.Errorf("spawn: %w", err)
	}
	return nil
}
