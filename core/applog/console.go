// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package applog

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
)

// printtoconsole must never block ConnectBlock / IBD. A full Windows stderr pipe
// (tray capture, hung reader) previously froze UTXO replay for minutes while the
// connect lock was held around applog.Line. Queue + drop under backpressure.
var (
	consoleOnce sync.Once
	consoleCh   chan string
	consoleDrop atomic.Uint64
)

func ensureConsoleWriter() {
	consoleOnce.Do(func() {
		consoleCh = make(chan string, 2048)
		go func() {
			for line := range consoleCh {
				_, _ = os.Stderr.WriteString(line)
			}
		}()
	})
}

func enqueueConsoleLine(level Level, category, message string) {
	if !printCons.Load() {
		return
	}
	ensureConsoleWriter()
	line := fmt.Sprintf("%s [%s] %s\n", level.String(), category, message)
	select {
	case consoleCh <- line:
	default:
		consoleDrop.Add(1)
	}
}

// ConsoleDrops reports how many printtoconsole lines were dropped (tests / diagnostics).
func ConsoleDrops() uint64 {
	return consoleDrop.Load()
}
