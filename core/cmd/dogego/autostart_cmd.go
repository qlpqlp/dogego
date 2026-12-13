// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dogego/applog"
	"dogego/autostart"
	"dogego/config"
	"dogego/ui"
)

const autostartUsage = "usage: dogego autostart enable|disable|status [-conf PATH] [-if-unconfigured]\n" +
	"  enable / disable  set autostart in dogecoinconf.json and register or remove the OS sign-in entry.\n" +
	"                    Before the setup wizard has run, the choice is recorded and the wizard applies it.\n" +
	"  -if-unconfigured  only record the choice when no dogecoinconf.json exists yet (installers)\n"

// runAutostart is the installer-facing autostart command (Inno Setup task, docs for
// macOS and Linux packages). It reuses the same registration as the setup wizard.
func runAutostart(args []string) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, autostartUsage)
		os.Exit(2)
	}
	action := strings.ToLower(strings.TrimSpace(args[0]))
	fs := flag.NewFlagSet("autostart", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	confFlag := fs.String("conf", "", "path to dogecoinconf.json (default: same search as the node)")
	ifUnconfigured := fs.Bool("if-unconfigured", false, "only record the choice when no dogecoinconf.json exists yet")
	if err := fs.Parse(args[1:]); err != nil {
		os.Exit(2)
	}

	var f config.File
	var confPath string
	if p := strings.TrimSpace(*confFlag); p != "" {
		abs, err := filepath.Abs(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if loaded, err := config.LoadFile(abs); err == nil {
			f, confPath = loaded, abs
		}
	} else {
		f, confPath = config.LoadFirst()
	}

	switch action {
	case "status":
		st := autostart.Current()
		fmt.Printf("platform:   %s\n", st.Platform)
		fmt.Printf("installed:  %v\n", st.Installed)
		if st.Method != "" {
			fmt.Printf("method:     %s\n", st.Method)
		}
		if st.Detail != "" {
			fmt.Printf("detail:     %s\n", st.Detail)
		}
		if confPath != "" {
			fmt.Printf("config:     %s (autostart %q)\n", confPath, f.Autostart)
		} else {
			fmt.Println("config:     none yet (setup wizard has not run)")
		}
		if v := config.InstallerAutostart(); v != "" {
			fmt.Printf("installer:  %s (applied by the setup wizard)\n", v)
		}
	case "enable", "disable":
		want := autostart.ValueLogin
		if action == "disable" {
			want = autostart.ValueDisable
		}
		if confPath == "" {
			if err := config.SaveInstallerAutostart(want); err != nil {
				fmt.Fprintf(os.Stderr, "autostart: %v\n", err)
				os.Exit(1)
			}
			if want == autostart.ValueDisable {
				_ = autostart.Remove()
			}
			fmt.Printf("No dogecoinconf.json yet. Recorded %q; the setup wizard applies it on first run.\n", want)
			return
		}
		if *ifUnconfigured {
			fmt.Printf("Config exists at %s; autostart left as configured (%q).\n", confPath, f.Autostart)
			return
		}
		f.Autostart = want
		if err := config.Save(confPath, f); err != nil {
			fmt.Fprintf(os.Stderr, "autostart: save %s: %v\n", confPath, err)
			os.Exit(1)
		}
		warn, err := ui.SyncAutostart(f, confPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "autostart: %v\n", err)
			os.Exit(1)
		}
		config.ClearInstallerAutostart()
		fmt.Printf("Autostart %s (%s).\n", action+"d", confPath)
		if warn != "" {
			fmt.Println(warn)
		}
	default:
		fmt.Fprint(os.Stderr, autostartUsage)
		os.Exit(2)
	}
}

// refreshStaleAutostart rewrites sign-in entries left by older builds (Windows
// cmd.exe wrapper that flashed a console window at every sign-in).
func refreshStaleAutostart(f config.File, confPath string) {
	if !autostart.Stale() {
		return
	}
	if _, err := ui.SyncAutostart(f, confPath); err != nil {
		fmt.Fprintf(os.Stderr, "DogeGo: autostart refresh: %v\n", err)
		return
	}
	applog.Line("ui", "autostart: replaced legacy sign-in entry with a direct dogego launch")
}

// dropLaunchServicesArgs removes the -psn_X_Y argument older macOS adds when a .app
// is opened from Finder; it is not a DogeGo flag.
func dropLaunchServicesArgs(args []string) []string {
	out := args[:0:0]
	for i, a := range args {
		if i > 0 && strings.HasPrefix(a, "-psn_") {
			continue
		}
		out = append(out, a)
	}
	return out
}
