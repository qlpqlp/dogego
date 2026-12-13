// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"testing"
	"time"
)

func TestSaveSnapshotAsync(t *testing.T) {
	u := NewUtxoCache()
	u.SetTipHeightForTest(42)
	dir := t.TempDir()
	path := UtxoSnapshotPath(dir)
	done := make(chan error, 1)
	started, err := u.SaveSnapshotAsync(path, func(e error) { done <- e })
	if err != nil || !started {
		t.Fatalf("started=%v err=%v", started, err)
	}
	started2, _ := u.SaveSnapshotAsync(path, nil)
	if started2 {
		t.Fatal("expected second async save to be deduped")
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatalf("onDone err=%v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("onDone not called")
	}
	if UtxoSnapshotSaveInFlight() {
		t.Fatal("snapshot still in flight")
	}
	tip, err := ReadUtxoSnapshotDiskTip(path)
	if err != nil || tip != 42 {
		t.Fatalf("disk tip=%d err=%v", tip, err)
	}
}
