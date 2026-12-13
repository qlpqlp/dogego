// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package extensions

import "testing"

func TestValidID(t *testing.T) {
	for _, id := range []string{"dogego.dogevm", "example.go", "org.foo.bar-baz"} {
		if !ValidID(id) {
			t.Errorf("%q should be valid", id)
		}
	}
	for _, id := range []string{"", "..", "../../etc", `..\..\Windows`, "dogego/../x", "dogego.x/..", "C:\\x", "nodot"} {
		if ValidID(id) {
			t.Errorf("%q should be invalid", id)
		}
	}
}

func TestUninstallRejectsTraversal(t *testing.T) {
	m := &Manager{rootDir: t.TempDir()}
	if err := m.Uninstall(`..\..\victim`, true); err == nil {
		t.Fatal("traversal id must be refused before any delete")
	}
}
