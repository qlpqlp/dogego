//go:build !windows

// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// macOS: AppleScript "choose file/folder" (the standard Finder sheet).
// Linux: zenity (GTK) or kdialog (KDE), whichever is installed.

func pickDialogAvailable() bool {
	switch runtime.GOOS {
	case "darwin":
		_, err := exec.LookPath("osascript")
		return err == nil
	default:
		if _, err := exec.LookPath("zenity"); err == nil {
			return true
		}
		_, err := exec.LookPath("kdialog")
		return err == nil
	}
}

func pickDialogPlatform(ctx context.Context, opts pickOptions) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		return pickDarwin(ctx, opts)
	default:
		if _, err := exec.LookPath("zenity"); err == nil {
			return pickZenity(ctx, opts)
		}
		if _, err := exec.LookPath("kdialog"); err == nil {
			return pickKDialog(ctx, opts)
		}
		return "", errPickUnsupported
	}
}

func appleScriptString(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	return "\"" + s + "\""
}

func pickDarwin(ctx context.Context, opts pickOptions) (string, error) {
	verb := "choose folder"
	if opts.Kind == pickFile {
		verb = "choose file"
	}
	script := verb + " with prompt " + appleScriptString(opts.Title)
	if opts.StartDir != "" {
		script += " default location (POSIX file " + appleScriptString(opts.StartDir) + ")"
	}
	script = "POSIX path of (" + script + ")"
	out, err := runPicker(ctx, "osascript", "-e", script)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "user canceled") || strings.Contains(err.Error(), "-128") {
			return "", errPickCanceled
		}
		return "", err
	}
	return out, nil
}

func pickZenity(ctx context.Context, opts pickOptions) (string, error) {
	args := []string{"--file-selection", "--title=" + opts.Title}
	if opts.Kind == pickFolder {
		args = append(args, "--directory")
	} else if opts.FilterName != "" && opts.FilterPattern != "" {
		pat := strings.ReplaceAll(opts.FilterPattern, ";", " ")
		args = append(args, "--file-filter="+opts.FilterName+" | "+pat, "--file-filter=All files | *")
	}
	if opts.StartDir != "" {
		args = append(args, "--filename="+strings.TrimSuffix(opts.StartDir, "/")+"/")
	}
	return runPicker(ctx, "zenity", args...)
}

func pickKDialog(ctx context.Context, opts pickOptions) (string, error) {
	start := opts.StartDir
	if start == "" {
		start = "."
	}
	var args []string
	if opts.Kind == pickFolder {
		args = []string{"--getexistingdirectory", start, "--title", opts.Title}
	} else {
		filter := ""
		if opts.FilterName != "" && opts.FilterPattern != "" {
			filter = opts.FilterName + " (" + strings.ReplaceAll(opts.FilterPattern, ";", " ") + ")"
		}
		args = []string{"--getopenfilename", start, filter, "--title", opts.Title}
	}
	return runPicker(ctx, "kdialog", args...)
}

// runPicker runs the dialog helper; exit status 1 means the operator canceled.
func runPicker(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", errPickCanceled
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s: %s", name, msg)
	}
	path := strings.TrimSpace(stdout.String())
	if path == "" {
		return "", errPickCanceled
	}
	return path, nil
}
