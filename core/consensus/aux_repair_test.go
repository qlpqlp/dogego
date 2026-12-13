// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
)

type auxFixtureRow struct {
	Height    int64  `json:"height"`
	HeaderHex string `json:"header_hex"`
	AuxHex    string `json:"aux_hex"`
}

// Test-only fixture: real mainnet merge-mined headers 371337..371339 placed at
// journal heights 1..3 (the journal does not check linkage). Their aux records
// are shifted down by one, as the old block-extend path left them, and the
// repair must restore each block's own auxpow from its stored body.
func TestRepairAuxTailFromBodiesRealignsShiftedRecords(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "mainnet_field_auxpow.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []auxFixtureRow
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) < 3 {
		t.Fatalf("fixture: %v rows=%d", err, len(rows))
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), gen[:])
	if err != nil {
		t.Fatal(err)
	}
	var headers, auxes [][]byte
	bodies := map[[32]byte][]byte{}
	for _, r := range rows[:3] {
		h80, _ := hex.DecodeString(r.HeaderHex)
		ab, _ := hex.DecodeString(r.AuxHex)
		headers = append(headers, h80)
		auxes = append(auxes, ab)
		bodies[pow.BlockHashLE(h80)] = append(append(append([]byte(nil), h80...), ab...), 0x00)
	}
	if err := j.AppendHeaders(headers); err != nil {
		t.Fatal(err)
	}
	aux, err := store.OpenHeaderAuxJournal(filepath.Join(dir, "headers_aux.bin"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := aux.EnsureRecordCount(1); err != nil {
		t.Fatal(err)
	}
	if err := aux.AppendEntries([][]byte{auxes[1], auxes[2], nil}); err != nil {
		t.Fatal(err)
	}
	body := func(h [32]byte) ([]byte, error) {
		if b, ok := bodies[h]; ok {
			return b, nil
		}
		return nil, fmt.Errorf("not stored")
	}

	// A body whose auxpow belongs to another block is refused and nothing is written.
	h2 := pow.BlockHashLE(headers[1])
	good2 := bodies[h2]
	bodies[h2] = append(append(append([]byte(nil), headers[1]...), auxes[2]...), 0x00)
	if _, err := RepairAuxTailFromBodies(j, aux, p, 1, body); err == nil {
		t.Fatal("repair accepted a body with the wrong auxpow")
	}
	if got, _ := aux.ReadAt(1); !bytes.Equal(got, auxes[1]) {
		t.Fatal("failed repair modified the aux journal")
	}
	bodies[h2] = good2

	n, err := RepairAuxTailFromBodies(j, aux, p, 1, body)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 || aux.RecordCount() != 4 {
		t.Fatalf("rewrote %d, records %d", n, aux.RecordCount())
	}
	for i := range headers {
		got, err := aux.ReadAt(int64(i + 1))
		if err != nil || !bytes.Equal(got, auxes[i]) {
			t.Fatalf("height %d aux not restored (%v)", i+1, err)
		}
	}
}
