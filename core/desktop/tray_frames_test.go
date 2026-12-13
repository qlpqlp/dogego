// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package desktop

import (
	"testing"
	"time"

	"dogego/ui"
)

func TestTrayRotationPhase(t *testing.T) {
	kind, hold := trayRotationPhase(0)
	if kind != "logo" || hold != 5*time.Second {
		t.Fatalf("open logo: %s %s", kind, hold)
	}
	kind, hold = trayRotationPhase(1)
	if kind != "status" || hold != 5*time.Second {
		t.Fatalf("first status: %s %s", kind, hold)
	}
	kind, hold = trayRotationPhase(2)
	if kind != "logo" || hold != 3*time.Second {
		t.Fatalf("coin return: %s %s", kind, hold)
	}
	kind, hold = trayRotationPhase(3)
	if kind != "status" || hold != 5*time.Second {
		t.Fatalf("second status: %s %s", kind, hold)
	}
	kind, hold = trayRotationPhase(4)
	if kind != "logo" || hold != 3*time.Second {
		t.Fatalf("later coin: %s %s", kind, hold)
	}
}

func TestTrayActivityMode(t *testing.T) {
	if trayActivityMode(0, false) != "idle" {
		t.Fatal("idle")
	}
	if trayActivityMode(3, false) != "running" {
		t.Fatal("running")
	}
	if trayActivityMode(3, true) != "mining" {
		t.Fatal("mining should win while peers are connected")
	}
	if trayActivityMode(0, true) != "mining" {
		t.Fatal("mining")
	}
}

func TestTrayActivityAssetsDecode(t *testing.T) {
	idle, idleDelay := decodeAnimatedFrames(ui.TrayIdlePNG())
	if len(idle) != 1 || len(idleDelay) != 1 {
		t.Fatalf("idle frames %d delays %d", len(idle), len(idleDelay))
	}
	mining, miningDelay := decodeAnimatedFrames(ui.TrayMiningGIF())
	if len(mining) < 2 || len(miningDelay) != len(mining) {
		t.Fatalf("mining frames %d delays %d", len(mining), len(miningDelay))
	}
	running, runningDelay := decodeAnimatedFrames(ui.TrayRunningGIF())
	if len(running) < 2 || len(runningDelay) != len(running) {
		t.Fatalf("running frames %d delays %d", len(running), len(runningDelay))
	}
	if b := trayFrameIcon(idle[0]); len(b) < 32 {
		t.Fatalf("idle icon %d bytes", len(b))
	}
}
