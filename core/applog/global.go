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

// sink is set by the node process so packages can emit lines without threading *Ring everywhere.
var sink atomic.Pointer[Ring]

var fileSink atomic.Pointer[FileSink]

// Register sets the global UI ring sink (nil disables Line).
func Register(r *Ring) {
	sink.Store(r)
}

// RegisterFile sets the persistent debug.log sink (nil disables file).
func RegisterFile(f *FileSink) {
	if old := fileSink.Swap(f); old != nil {
		_ = old.Close()
	}
}

// FilePath returns the active debug.log path, if any.
func FilePath() string {
	if f := fileSink.Load(); f != nil {
		return f.Path()
	}
	return ""
}

// emit writes to ring, file, and optional stderr.
// Debug/Trace stay on debug.log only. Info lines feed the web Console ring only
// while a UI log session is active (Console tab open, or Overview sync-log toggle).
// printtoconsole mirrors Info to stderr through a non-blocking queue so a full
// Windows pipe cannot stall ConnectBlock.
func emit(level Level, category, message string) {
	if level <= LevelInfo && UIConsoleActive() {
		if r := sink.Load(); r != nil {
			r.Add(category, message)
		}
	}
	if f := fileSink.Load(); f != nil {
		f.Write(level, category, message)
	}
	if level <= LevelInfo {
		enqueueConsoleLine(level, category, message)
	}
}

// Line appends one operator log line (Info) to the registered sinks.
func Line(category, message string) {
	emit(LevelInfo, category, message)
}

// Error logs at error level (always emitted like Line for operators).
func Error(category, message string) {
	emit(LevelError, category, message)
}

// Warn logs at warn level.
func Warn(category, message string) {
	emit(LevelWarn, category, message)
}

// Debug logs when -debuglevel>=debug and category is enabled.
func Debug(category, message string) {
	if !Enabled(LevelDebug, category) {
		return
	}
	emit(LevelDebug, category, message)
}

// Trace logs at max verbosity (handshakes, wire messages, loops).
func Trace(category, message string) {
	if !Enabled(LevelTrace, category) {
		return
	}
	emit(LevelTrace, category, message)
}

// Debugf formats then Debug.
func Debugf(category, format string, args ...interface{}) {
	if !Enabled(LevelDebug, category) {
		return
	}
	emit(LevelDebug, category, fmt.Sprintf(format, args...))
}

// Tracef formats then Trace.
func Tracef(category, format string, args ...interface{}) {
	if !Enabled(LevelTrace, category) {
		return
	}
	emit(LevelTrace, category, fmt.Sprintf(format, args...))
}

// Configure applies Core-like debug settings. logPath empty disables file unless categories/level need it.
func Configure(levelCSV, categoriesCSV, logPath string, printToConsole bool) error {
	SetCategories(categoriesCSV)
	lvl := ParseLevel(levelCSV)
	cats := strings.TrimSpace(categoriesCSV)
	if cats != "" && (strings.TrimSpace(levelCSV) == "" || lvl < LevelDebug) {
		// Core -debug without an explicit level: turn on detailed logging.
		if strings.EqualFold(cats, "1") || strings.EqualFold(cats, "all") || cats == "*" {
			lvl = LevelTrace
		} else {
			lvl = LevelDebug
		}
	}
	SetLevel(lvl)
	SetPrintToConsole(printToConsole)
	wantFile := strings.TrimSpace(logPath) != "" ||
		GetLevel() >= LevelDebug ||
		CategoriesCSV() != ""
	if !wantFile {
		RegisterFile(nil)
		return nil
	}
	path := strings.TrimSpace(logPath)
	if path == "" {
		path = "debug.log"
	}
	fs, err := OpenFileSink(path)
	if err != nil {
		return err
	}
	RegisterFile(fs)
	Line("config", fmt.Sprintf("debug.log=%s level=%s categories=%s", FilePath(), GetLevel().String(), CategoriesCSV()))
	return nil
}
