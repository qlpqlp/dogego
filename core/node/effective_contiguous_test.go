package node

import (
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

func TestNoteTrustedContiguousFloorMonotonic(t *testing.T) {
	bs := NewBlockStoreCtx(nil, nil, chain.Params{}, nil, nil, nil)
	bs.NoteTrustedContiguousFloor(100)
	bs.NoteTrustedContiguousFloor(50)
	if got := bs.TrustedContiguousFloor(); got != 100 {
		t.Fatalf("floor=%d want 100", got)
	}
	bs.NoteTrustedContiguousFloor(150)
	if got := bs.TrustedContiguousFloor(); got != 150 {
		t.Fatalf("floor=%d want 150", got)
	}
}

func TestEffectiveContiguousForIBDWithoutJournalKeepsSoftSeed(t *testing.T) {
	bs := NewBlockStoreCtx(nil, nil, chain.Params{}, nil, nil, nil)
	bs.SeedContiguousTip(200)
	bs.NoteTrustedContiguousFloor(100)
	// SoftSeed above trusted floor must clamp for IBD (mid-hole safety).
	if got := bs.EffectiveContiguousForIBD(100); got != 100 {
		t.Fatalf("got %d want trusted floor 100", got)
	}
}

func TestEffectiveContiguousCachedCaughtUpIgnoresStaleFloor(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	const tipH = int64(100)
	appendFakeHeaderChain(t, j, g80[:], int(tipH))
	utxo := store.NewUtxoCache()
	utxo.SetTipHeightForTest(tipH)
	bs := NewBlockStoreCtx(j, nil, p, nil, nil, utxo)
	bs.SeedContiguousTip(tipH)
	bs.NoteTrustedContiguousFloor(50)
	if got := bs.EffectiveContiguousCached(50); got != tipH {
		t.Fatalf("cached=%d want %d (connected tip must not report the stale checkpoint)", got, tipH)
	}
	bs.Utxo = nil
	if got := bs.EffectiveContiguousCached(50); got != 50 {
		t.Fatalf("cached=%d want 50 when chainstate has not reached the tip", got)
	}
	utxo.SetTipHeightForTest(80)
	bs.Utxo = utxo
	if got := bs.EffectiveContiguousCached(50); got != tipH {
		t.Fatalf("cached=%d want %d once chainstate has passed the old checkpoint", got, tipH)
	}
}

func TestEffectiveContiguousClampsSoftSeedAboveCheckpointFloor(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	const tipH = 100
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	writeTestCoverageBodyFile(t, j, rs, tipH)
	bs.SoftSeedContiguousFromCheckpoint(tipH)
	bs.NoteTrustedContiguousFloor(50)
	got := bs.EffectiveContiguousForIBD(50)
	if got != 50 {
		t.Fatalf("EffectiveContiguous=%d want checkpoint floor 50 (SoftSeed tip with mid-hole risk)", got)
	}
	if !BodiesBehindHeaders(bs) {
		t.Fatal("bodies must report behind after SoftSeed clamp to floor")
	}
	if ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("getdata must run after SoftSeed clamp to floor")
	}
}

func TestEffectiveContiguousKeepsRealTipAboveStaleFloor(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	const tipH = 100
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	writeTestCoverageBodyFile(t, j, rs, tipH-1)
	writeTestCoverageBodyFile(t, j, rs, tipH)
	bs.SeedContiguousTip(tipH)
	bs.NoteTrustedContiguousFloor(50)
	got := bs.EffectiveContiguousForIBD(50)
	if got != tipH {
		t.Fatalf("EffectiveContiguous=%d want real tip %d (stale floor must not rewind)", got, tipH)
	}
	if bs.TrustedContiguousFloor() != tipH {
		t.Fatalf("floor=%d want %d", bs.TrustedContiguousFloor(), tipH)
	}
}

func TestEffectiveContiguousKeepsIBDProgressAboveFloor(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	const tipH = 200
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	// Real IBD advance: contiguous moved past the last checkpoint floor but is still
	// far below the header tip - must not rewind to the floor.
	const floor, cont = int64(50), int64(150)
	bs.SeedContiguousTip(cont)
	bs.NoteTrustedContiguousFloor(floor)
	got := bs.EffectiveContiguousForIBD(floor)
	if got != cont {
		t.Fatalf("EffectiveContiguous=%d want IBD progress %d (must not clamp to floor %d)", got, cont, floor)
	}
	if bs.ContiguousRawHeight() != cont {
		t.Fatalf("ContiguousRawHeight=%d was destructively clamped; want %d", bs.ContiguousRawHeight(), cont)
	}
}

func TestEffectiveContiguousClampsSoftSeedWhenTrustedFloorMatchesMissingTip(t *testing.T) {
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderChain(dir, g80[:])
	if err != nil {
		t.Fatal(err)
	}
	const tipH = 50
	appendFakeHeaderChain(t, j, g80[:], tipH)
	rs, err := store.OpenRawBlockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, p, rs, nil, nil)
	if err := EnsureLocalGenesis(bs); err != nil {
		t.Fatal(err)
	}
	// Reproduce live freeze: SoftSeed + TrustedFloor both = header tip, tip body missing.
	bs.SoftSeedContiguousFromCheckpoint(tipH)
	bs.NoteTrustedContiguousFloor(tipH)
	got := bs.EffectiveContiguousForIBD(-1)
	if got >= tipH {
		t.Fatalf("EffectiveContiguous=%d must clamp below tip %d when tip body is missing", got, tipH)
	}
	if !BodiesBehindHeaders(bs) {
		t.Fatal("bodies must report behind after SoftSeed tip clamp")
	}
	if ShouldDeferBodyDownloadUntilHeadersCaught(bs) {
		t.Fatal("getdata must not defer after SoftSeed tip clamp")
	}
}
