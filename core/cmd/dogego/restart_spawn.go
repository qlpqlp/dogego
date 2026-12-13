// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dogego/config"
)

const restartWaitPIDFlag = "-waitpid"

// openRestartLog appends the replacement process output. The child used to
// start with stderr discarded, so a lock failure left no line in debug.log.
func openRestartLog(args []string) *os.File {
	dir := datadirFromRestartArgs(args)
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.OpenFile(filepath.Join(dir, "dogego_restart.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}
	fmt.Fprintf(f, "\n---- restart %s ----\n", time.Now().Format(time.RFC3339))
	return f
}

func datadirFromRestartArgs(args []string) string {
	for i, arg := range args {
		if arg == "-datadir" && i+1 < len(args) {
			return strings.TrimSpace(args[i+1])
		}
		if strings.HasPrefix(arg, "-datadir=") {
			return strings.TrimSpace(strings.TrimPrefix(arg, "-datadir="))
		}
	}
	return ""
}

func parseWaitPIDArg(args []string) int {
	for _, arg := range args {
		if strings.HasPrefix(arg, restartWaitPIDFlag+"=") {
			n, err := parsePositiveInt(strings.TrimPrefix(arg, restartWaitPIDFlag+"="))
			if err == nil {
				return n
			}
		}
	}
	return 0
}

func parsePositiveInt(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not a number")
		}
		n = n*10 + int(c-'0')
		if n <= 0 {
			return 0, fmt.Errorf("not positive")
		}
	}
	return n, nil
}

func filterRestartArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == restartWaitPIDFlag || arg == replaceTargetFlag {
			if i+1 < len(args) {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, restartWaitPIDFlag+"=") || strings.HasPrefix(arg, replaceTargetFlag+"=") {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func stripFlag(args []string, name string) []string {
	prefix := name + "="
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == name || strings.HasPrefix(arg, prefix) {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func hasFlag(args []string, name string) bool {
	prefix := name + "="
	for _, arg := range args {
		if arg == name || strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

func buildRestartChildArgs(parentPID int) []string {
	restartSub := "node"
	extra := os.Args[1:]
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "node", "spvnode":
			restartSub = os.Args[1]
			extra = os.Args[2:]
		}
	}
	args := append([]string{restartSub}, filterRestartArgs(extra)...)
	args = stripFlag(args, "-nobrowser")
	// The rebuild is one-shot: a restart mid-replay must resume, not wipe again.
	args = stripFlag(args, "-reindex-chainstate")
	args = stripFlag(args, "--reindex-chainstate")
	appendConfigRestartFlags(&args)
	// A desktop restart opens the dashboard. Login autostart still passes
	// -nobrowser itself. Do not copy that flag onto an in-app restart.
	if parentPID > 0 {
		args = append(args, fmt.Sprintf("%s=%d", restartWaitPIDFlag, parentPID))
	}
	return args
}

func appendConfigRestartFlags(args *[]string) {
	if hasFlag(*args, "-datadir") {
		return
	}
	f, _ := config.LoadFirst()
	if f.DataDir == "" {
		return
	}
	*args = append(*args, "-datadir="+strings.TrimSpace(f.DataDir))
	if !hasFlag(*args, "-network") && strings.TrimSpace(f.Network) != "" {
		*args = append(*args, "-network="+strings.TrimSpace(f.Network))
	}
}

// buildApplyChildArgs returns argv for launching an update binary then replacing the install path.
func buildApplyChildArgs(parentPID int, replaceTarget string) []string {
	args := buildRestartChildArgs(parentPID)
	if strings.TrimSpace(replaceTarget) != "" {
		args = append(args, replaceTargetFlag+"="+replaceTarget)
	}
	return args
}
