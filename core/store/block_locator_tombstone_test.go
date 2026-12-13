package store

import (
	"path/filepath"
	"testing"
)

// TestLocatorRemoveSurvivesReload: a removed locator must stay removed after
// the journal is reloaded, or a purged body counts as stored after restart.
func TestLocatorRemoveSurvivesReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, locatorJournalFileName)
	var a, b [32]byte
	a[0], b[0] = 1, 2
	lm := &locatorMem{m: map[[32]byte]blockLocator{}, path: path}
	if err := lm.put(a, blockLocator{FileNum: 0, Offset: 8, RecordLen: 100}); err != nil {
		t.Fatal(err)
	}
	if err := lm.put(b, blockLocator{FileNum: 0, Offset: 200, RecordLen: 50}); err != nil {
		t.Fatal(err)
	}
	lm.remove(a)
	_ = lm.close()

	re := &locatorMem{m: map[[32]byte]blockLocator{}, path: path}
	if err := re.load(); err != nil {
		t.Fatal(err)
	}
	if _, ok := re.get(a); ok {
		t.Fatal("removed locator came back after reload")
	}
	if loc, ok := re.get(b); !ok || loc.Offset != 200 {
		t.Fatalf("kept locator lost: %+v ok=%v", loc, ok)
	}
	if err := re.put(a, blockLocator{FileNum: 1, Offset: 8, RecordLen: 100}); err != nil {
		t.Fatal(err)
	}
	_ = re.close()
	again := &locatorMem{m: map[[32]byte]blockLocator{}, path: path}
	if err := again.load(); err != nil {
		t.Fatal(err)
	}
	if loc, ok := again.get(a); !ok || loc.FileNum != 1 {
		t.Fatalf("re-put after remove lost: %+v ok=%v", loc, ok)
	}
}
