package store

import "testing"

// TestRemoveSpentOutpointPersistsAcrossFlush uses a test-only fixture coin to
// check that a resurrected coin removed from disk stays gone after reopen.
func TestRemoveSpentOutpointPersistsAcrossFlush(t *testing.T) {
	dir := t.TempDir()
	disk, _, err := OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	var h [32]byte
	h[0] = 0xab
	disk.RestoreMissingOutpoint(h, 1, UtxoEntry{Value: 5000, PkScript: []byte{0x51}, Height: 7})
	if err := disk.Flush(); err != nil {
		t.Fatal(err)
	}
	disk.Close()

	disk, _, err = OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := disk.OutpointUnspent(h, 1); !ok {
		t.Fatal("fixture coin not on disk after reopen")
	}
	if !disk.RemoveSpentOutpoint(h, 1) {
		t.Fatal("RemoveSpentOutpoint missed a disk-only coin")
	}
	if disk.RemoveSpentOutpoint(h, 1) {
		t.Fatal("second remove reported a coin")
	}
	if disk.RemoveSpentOutpoint(h, 2) {
		t.Fatal("absent outpoint reported removed")
	}
	if err := disk.Flush(); err != nil {
		t.Fatal(err)
	}
	disk.Close()

	disk, _, err = OpenUtxoCache(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if ok, _ := disk.OutpointUnspent(h, 1); ok {
		t.Fatal("removed coin came back after reopen")
	}
}
