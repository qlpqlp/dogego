// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package applog

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// Level mirrors Core-style verbosity: Info is always for operator Line();
// Debug/Trace require -debuglevel and matching categories.
type Level int32

const (
	LevelOff   Level = 0
	LevelError Level = 1
	LevelWarn  Level = 2
	LevelInfo  Level = 3
	LevelDebug Level = 4
	LevelTrace Level = 5 // max: handshakes, wire msgs, loops, indexing detail
)

func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return LevelInfo
	case "0", "off", "none":
		return LevelOff
	case "1", "error":
		return LevelError
	case "2", "warn", "warning":
		return LevelWarn
	case "3":
		return LevelInfo
	case "4", "debug":
		return LevelDebug
	case "5", "trace", "max", "all":
		return LevelTrace
	default:
		return LevelInfo
	}
}

func (l Level) String() string {
	switch l {
	case LevelOff:
		return "off"
	case LevelError:
		return "error"
	case LevelWarn:
		return "warn"
	case LevelInfo:
		return "info"
	case LevelDebug:
		return "debug"
	case LevelTrace:
		return "trace"
	default:
		return fmt.Sprintf("level(%d)", int(l))
	}
}

var (
	minLevel   atomic.Int32
	categories atomic.Value // map[string]bool; empty + level<=info = ops only via Line
	printCons  atomic.Bool
	// uiConsoleActive gates the in-memory web Console ring. Off by default so IBD
	// does not pay ring mutex traffic until the Console tab (or Overview sync log) is open.
	uiConsoleActive atomic.Bool
	// quietHotPath suppresses Trace/Debug for wire-heavy categories during body IBD so
	// max -debug=all does not serialize every getdata/block frame onto debug.log.
	quietHotPath atomic.Bool
)

func init() {
	minLevel.Store(int32(LevelInfo))
	categories.Store(map[string]bool{})
}

// SetQuietHotPath enables IBD-safe logging (drops netmsg/index Trace/Debug).
func SetQuietHotPath(on bool) {
	quietHotPath.Store(on)
}

// QuietHotPath reports whether wire Trace is suppressed for IBD.
func QuietHotPath() bool {
	return quietHotPath.Load()
}

// SetLevel sets the global minimum level for Debug/Trace (Info Line always emits when sink set).
func SetLevel(l Level) {
	minLevel.Store(int32(l))
}

// GetLevel returns the configured minimum level.
func GetLevel() Level {
	return Level(minLevel.Load())
}

// SetCategories parses a Core-style -debug CSV: "1", "all", "net,ibd,netmsg".
// Empty means no extra debug categories (Line/Info still work).
func SetCategories(csv string) {
	m := map[string]bool{}
	s := strings.ToLower(strings.TrimSpace(csv))
	if s == "" {
		categories.Store(m)
		return
	}
	if s == "1" || s == "all" || s == "*" {
		m["all"] = true
		categories.Store(m)
		return
	}
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		// Aliases
		switch p {
		case "block":
			m["ibd"] = true
			m["block"] = true
		case "netmsg", "message", "messages":
			m["netmsg"] = true
		case "peer", "peers":
			m["peer"] = true
			m["net"] = true
		case "index", "indexer", "indexing":
			m["index"] = true
			m["indexer"] = true
		default:
			m[p] = true
		}
	}
	categories.Store(m)
}

// SetPrintToConsole mirrors Info lines to stderr when true (async; never blocks callers).
func SetPrintToConsole(on bool) {
	printCons.Store(on)
}

// PrintToConsole reports whether stderr mirroring is enabled.
func PrintToConsole() bool {
	return printCons.Load()
}

// SetUIConsoleActive enables or disables the in-memory web Console ring feed.
func SetUIConsoleActive(on bool) {
	uiConsoleActive.Store(on)
}

// UIConsoleActive reports whether the web Console (or Overview sync log) wants live lines.
func UIConsoleActive() bool {
	return uiConsoleActive.Load()
}

func categoryMap() map[string]bool {
	v := categories.Load()
	if v == nil {
		return map[string]bool{}
	}
	m, _ := v.(map[string]bool)
	return m
}

// Enabled reports whether category is active at the given level (Core LogAcceptCategory-ish).
func Enabled(level Level, category string) bool {
	if level <= LevelInfo {
		return Level(minLevel.Load()) >= level || level == LevelInfo
	}
	if quietHotPath.Load() && level >= LevelDebug {
		cat := strings.ToLower(strings.TrimSpace(category))
		switch cat {
		case "netmsg", "index", "indexer", "ui":
			return false
		}
	}
	cur := Level(minLevel.Load())
	if cur < level {
		return false
	}
	m := categoryMap()
	if m["all"] {
		return true
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	if cat == "" {
		return false
	}
	if m[cat] {
		return true
	}
	// At max (trace) with any category configured, also accept common aliases.
	if cur >= LevelTrace && len(m) > 0 {
		if cat == "block" && m["ibd"] {
			return true
		}
	}
	return false
}

// CategoriesCSV returns the active category filter for status APIs.
func CategoriesCSV() string {
	m := categoryMap()
	if m["all"] {
		return "all"
	}
	parts := make([]string, 0, len(m))
	for k := range m {
		parts = append(parts, k)
	}
	return strings.Join(parts, ",")
}
