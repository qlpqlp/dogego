package node

import (
	"errors"
	"testing"

	"dogego/pow"
	"dogego/store"
)

// TestInputsUnavailableRepairSkipsConnectedHeight: a stale "inputs unavailable"
// from a worker that lost the connect race must not start a funding repair.
func TestInputsUnavailableRepairSkipsConnectedHeight(t *testing.T) {
	dir := t.TempDir()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	genesisRaw := store.MakeTestBlockRaw(t, g80[:])
	j, err := store.OpenHeaderJournal(dir+"/h.bin", genesisRaw[:80])
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = rs.Put(pow.BlockHashLE(genesisRaw[:80]), genesisRaw)
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(10)
	bs := &BlockStoreCtx{Journal: j, Raw: rs, Utxo: utxo}

	utxoInputsRepairMu.Lock()
	utxoInputsRepairLastAt = utxoInputsRepairLastAt.AddDate(-1, 0, 0)
	before := utxoInputsRepairLastAt
	utxoInputsRepairMu.Unlock()
	defer clearUtxoInputsUnavailableStreak()

	errInputs := errors.New("connect height 10: tx 1: bad-txns: inputs unavailable")
	for _, h := range []int64{10, 9} {
		if maybeRepairUtxoOnInputsUnavailable(bs, h, errInputs) {
			t.Fatalf("repair ran for already-connected height %d (tip 10)", h)
		}
	}
	utxoInputsRepairMu.Lock()
	after := utxoInputsRepairLastAt
	inFlight := utxoInputsRepairInFlight
	utxoInputsRepairMu.Unlock()
	if !after.Equal(before) || inFlight {
		t.Fatal("stale error consumed the repair slot")
	}
}
