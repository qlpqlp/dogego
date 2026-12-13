package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Test-only: appends must not rewrite the offsets index synchronously; the
// index is published lazily and the loader tail-scans anything unflushed.
func TestHeaderAuxAppendDoesNotRewriteIndexSynchronously(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	blobs := make([][]byte, 8)
	for i := range blobs {
		blobs[i] = []byte{byte(i), 0x01}
	}
	if err := a.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".idx"); !os.IsNotExist(err) {
		t.Fatalf("index must not be written synchronously on append; stat err=%v", err)
	}
	a.mu.RLock()
	dirty := a.idxDirty
	a.mu.RUnlock()
	if !dirty {
		t.Fatal("append must mark the index dirty")
	}
	// Reopen without any index: full rescan path still yields every record.
	b, err := OpenHeaderAuxJournal(path, 8)
	if err != nil {
		t.Fatal(err)
	}
	if b.RecordCount() != 8 {
		t.Fatalf("records after reopen: %d", b.RecordCount())
	}
	got, err := b.ReadAt(5)
	if err != nil || len(got) != 2 || got[0] != 5 {
		t.Fatalf("read 5: %v %v", got, err)
	}
}

// Test-only: once the lazy window has elapsed, an append publishes the index
// in the background and a reopen uses it.
func TestHeaderAuxLazyIndexPublishesAfterWindow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.idxLastSave = time.Now().Add(-2 * auxIndexLazyPersistEvery)
	a.mu.Unlock()
	blobs := make([][]byte, 16)
	for i := range blobs {
		blobs[i] = []byte{byte(i), 0x02, 0x03}
	}
	if err := a.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if st, err := os.Stat(path + ".idx"); err == nil && st.Size() == 24+16*8 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lazy index was not published")
		}
		time.Sleep(10 * time.Millisecond)
	}
	b, err := OpenHeaderAuxJournal(path, 16)
	if err != nil {
		t.Fatal(err)
	}
	if b.RecordCount() != 16 {
		t.Fatalf("records via lazy idx: %d", b.RecordCount())
	}
	got, err := b.ReadAt(15)
	if err != nil || len(got) != 3 || got[0] != 15 {
		t.Fatalf("read 15: %v %v", got, err)
	}
}

// Test-only: a background snapshot taken before an offset-shifting change must
// not overwrite the index written by that change (generation guard).
func TestHeaderAuxLazyIndexGenerationGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "headers_aux.bin")
	a, err := OpenHeaderAuxJournal(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	blobs := make([][]byte, 10)
	for i := range blobs {
		blobs[i] = []byte{byte(i), 0x04, 0x05}
	}
	if err := a.AppendEntries(blobs); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	stale := make([]int64, len(a.offsets))
	copy(stale, a.offsets)
	staleGen := a.idxGen
	st, _ := os.Stat(path)
	staleSize := st.Size()
	a.mu.Unlock()

	// Truncate (synchronous persist, bumps idxGen) → the stale snapshot must be dropped.
	if err := a.TruncateToHeight(4); err != nil {
		t.Fatal(err)
	}
	a.writeOffsetIndexSnapshot(stale, staleSize, staleGen)

	data, err := os.ReadFile(path + ".idx")
	if err != nil {
		t.Fatal(err)
	}
	if want := 24 + 5*8; len(data) != want {
		t.Fatalf("stale snapshot overwrote index: size %d want %d", len(data), want)
	}
	if _, err := os.Stat(path + ".idx.lazy.tmp"); !os.IsNotExist(err) {
		t.Fatalf("stale tmp must be removed: %v", err)
	}
}
