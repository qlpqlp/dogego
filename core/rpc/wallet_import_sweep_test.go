// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSweepGeneratedImportDumps(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "operator.dump")
	native := filepath.Join(dir, "dogego_native_import_20260101_010101.dump")
	core := filepath.Join(dir, "dogego_core_import_20260101_010101.dump")
	other := filepath.Join(dir, "dogego_notes_import_x.dump")
	for _, p := range []string{keep, native, core, other} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n := SweepGeneratedImportDumps(dir); n != 2 {
		t.Fatalf("removed %d", n)
	}
	if _, err := os.Stat(native); !os.IsNotExist(err) {
		t.Fatal("native dump should be gone")
	}
	if _, err := os.Stat(core); !os.IsNotExist(err) {
		t.Fatal("core dump should be gone")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("operator-shaped name should stay")
	}
}
