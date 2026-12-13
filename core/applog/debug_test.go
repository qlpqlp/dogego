// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package applog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureAllTraceWritesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "debug.log")
	if err := Configure("trace", "all", path, false); err != nil {
		t.Fatal(err)
	}
	defer RegisterFile(nil)
	if FilePath() != path {
		t.Fatalf("path=%q want %q", FilePath(), path)
	}
	if GetLevel() != LevelTrace {
		t.Fatalf("level=%s", GetLevel())
	}
	if !Enabled(LevelTrace, "netmsg") {
		t.Fatal("netmsg should be enabled at trace/all")
	}
	Trace("netmsg", "hello wire")
	Debug("ibd", "hello ibd")
	if f := fileSink.Load(); f != nil {
		f.Sync()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "hello wire") || !strings.Contains(s, "hello ibd") {
		t.Fatalf("log missing lines: %s", s)
	}
}

func TestDebugGatedWithoutCategory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "debug.log")
	if err := Configure("debug", "net", path, false); err != nil {
		t.Fatal(err)
	}
	defer RegisterFile(nil)
	Debug("ibd", "should-not-appear")
	Debug("net", "should-appear")
	if f := fileSink.Load(); f != nil {
		f.Sync()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "should-not-appear") {
		t.Fatal("ibd leaked without category")
	}
	if !strings.Contains(s, "should-appear") {
		t.Fatal("net missing")
	}
}

func TestEmitTraceSkipsRingAndConsole(t *testing.T) {
	r := New(16)
	Register(r)
	defer Register(nil)
	SetUIConsoleActive(true)
	defer SetUIConsoleActive(false)
	dir := t.TempDir()
	path := filepath.Join(dir, "debug.log")
	if err := Configure("trace", "all", path, true); err != nil {
		t.Fatal(err)
	}
	defer RegisterFile(nil)
	Trace("netmsg", "trace-should-not-ring")
	Line("net", "info-should-ring")
	if f := fileSink.Load(); f != nil {
		f.Sync()
	}
	foundTrace, foundInfo := false, false
	for _, e := range r.Snapshot() {
		if strings.Contains(e.Msg, "trace-should-not-ring") {
			foundTrace = true
		}
		if strings.Contains(e.Msg, "info-should-ring") {
			foundInfo = true
		}
	}
	if foundTrace {
		t.Fatal("trace must not enter the UI ring")
	}
	if !foundInfo {
		t.Fatal("info should enter the UI ring")
	}
}

func TestUIConsoleGateSkipsRingWhenInactive(t *testing.T) {
	r := New(16)
	Register(r)
	defer Register(nil)
	SetUIConsoleActive(false)
	Line("net", "inactive-should-skip")
	if len(r.Snapshot()) != 0 {
		t.Fatal("ring must stay empty while UI console session is off")
	}
	SetUIConsoleActive(true)
	defer SetUIConsoleActive(false)
	Line("net", "active-should-appear")
	if len(r.Snapshot()) != 1 || r.Snapshot()[0].Msg != "active-should-appear" {
		t.Fatalf("want one active line, got %#v", r.Snapshot())
	}
}

func TestParseLevel(t *testing.T) {
	if ParseLevel("trace") != LevelTrace {
		t.Fatal()
	}
	if ParseLevel("max") != LevelTrace {
		t.Fatal()
	}
}
