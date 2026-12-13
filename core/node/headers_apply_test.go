// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

const (
	testHardBits = uint32(0x1e0fffff)
	testEasyBits = uint32(0x207fffff)
)

func setHeaderBits(h []byte, bits uint32) {
	binary.LittleEndian.PutUint32(h[72:76], bits)
}

func genesisHeaderBits(g80 []byte) uint32 {
	return binary.LittleEndian.Uint32(g80[72:76])
}

func TestPrepareHeadersForConnect_reorgTruncate(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	alt := buildAltForkHeaders(g80[:], 2, genesisHeaderBits(g80[:]))
	decoded := make([]wire.DecodedHeader, len(alt))
	for i, h := range alt {
		decoded[i] = wire.DecodedHeader{Header80: h}
	}
	if err := prepareHeadersForConnect(j, nil, decoded, nil); err != nil {
		t.Fatal(err)
	}
	tip, err := j.TipHeight()
	if err != nil || tip != 0 {
		t.Fatalf("after reorg prep tip=%d err=%v", tip, err)
	}
}

func TestHeaderChainWriteReorgTruncateNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	alt := buildAltForkHeaders(g80[:], 2, genesisHeaderBits(g80[:]))
	decoded := make([]wire.DecodedHeader, len(alt))
	for i, h := range alt {
		decoded[i] = wire.DecodedHeader{Header80: h}
	}
	done := make(chan error, 1)
	go func() {
		done <- withHeaderChainWriteErr(func() error {
			return prepareHeadersForConnectImpl(j, nil, decoded, nil)
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("prepareHeadersForConnect under write lock: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reorg truncate deadlocked while header write lock held")
	}
	tip, err := j.TipHeight()
	if err != nil || tip != 0 {
		t.Fatalf("after reorg under lock tip=%d err=%v want 0", tip, err)
	}
}

func TestPrepareHeadersForConnect_rejectsLowWorkFork(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	setHeaderBits(g80[:], testHardBits)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	setHeaderBits(h1, testHardBits)
	h1Hash := pow.BlockHashLE(h1)
	h2 := append([]byte(nil), h1...)
	copy(h2[4:36], h1Hash[:])
	h2[76] ^= 0x22
	setHeaderBits(h2, testHardBits)
	if err := j.AppendHeaders([][]byte{h1, h2}); err != nil {
		t.Fatal(err)
	}
	low := append([]byte(nil), g80[:]...)
	copy(low[4:36], genHash[:])
	low[76] ^= 0x33
	setHeaderBits(low, testEasyBits)
	err = prepareHeadersForConnect(j, nil, []wire.DecodedHeader{{Header80: low}}, nil)
	if err == nil || !strings.Contains(err.Error(), "insufficient chain work") {
		t.Fatalf("want insufficient chain work error, got %v", err)
	}
	tip, _ := j.TipHeight()
	if tip != 2 {
		t.Fatalf("journal tip should stay 2, got %d", tip)
	}
}

func TestPrepareHeadersForConnect_chainElectionReject(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	alt := buildAltForkHeaders(g80[:], 2, genesisHeaderBits(g80[:]))
	decoded := make([]wire.DecodedHeader, len(alt))
	for i, h := range alt {
		decoded[i] = wire.DecodedHeader{Header80: h}
	}
	bs := &BlockStoreCtx{
		chainElection: func(_ context.Context, forkAt int64, _ [32]byte, _ []wire.DecodedHeader, _ *big.Int) error {
			if forkAt != 0 {
				t.Fatalf("forkAt %d", forkAt)
			}
			return fmt.Errorf("headers: fork rejected (election test)")
		},
	}
	err = prepareHeadersForConnect(j, nil, decoded, bs)
	if err == nil || !strings.Contains(err.Error(), "fork rejected") {
		t.Fatalf("got %v", err)
	}
	tip, _ := j.TipHeight()
	if tip != 1 {
		t.Fatalf("tip %d want 1", tip)
	}
}

func TestPrepareHeadersForConnect_preciousOverridesLowWork(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	setHeaderBits(g80[:], testHardBits)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	setHeaderBits(h1, testHardBits)
	h1Hash := pow.BlockHashLE(h1)
	h2 := append([]byte(nil), h1...)
	copy(h2[4:36], h1Hash[:])
	h2[76] ^= 0x22
	setHeaderBits(h2, testHardBits)
	if err := j.AppendHeaders([][]byte{h1, h2}); err != nil {
		t.Fatal(err)
	}
	low := append([]byte(nil), g80[:]...)
	copy(low[4:36], genHash[:])
	low[76] ^= 0x33
	setHeaderBits(low, testEasyBits)
	pol, err := store.LoadChainPolicy(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pol.SetPrecious(pow.BlockHashHex(low)); err != nil {
		t.Fatal(err)
	}
	bs := &BlockStoreCtx{Policy: pol}
	err = prepareHeadersForConnect(j, nil, []wire.DecodedHeader{{Header80: low}}, bs)
	if err == nil || !strings.Contains(err.Error(), "insufficient chain work") {
		t.Fatalf("precious must not adopt a lighter fork: %v", err)
	}
	tip, _ := j.TipHeight()
	if tip != 2 {
		t.Fatalf("tip %d want 2 when precious work is lower", tip)
	}
}

func TestPrepareHeadersForConnect_preciousPrefersEqualWork(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	setHeaderBits(g80[:], testHardBits)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendChainedHeaders(t, j, g80[:], 2, testHardBits)
	alt := buildAltForkHeaders(g80[:], 2, testHardBits)
	pol, err := store.LoadChainPolicy(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pol.SetPrecious(pow.BlockHashHex(alt[1])); err != nil {
		t.Fatal(err)
	}
	decoded := []wire.DecodedHeader{{Header80: alt[0]}, {Header80: alt[1]}}
	bs := &BlockStoreCtx{Policy: pol}
	if err := prepareHeadersForConnect(j, nil, decoded, bs); err != nil {
		t.Fatalf("equal-work precious fork: %v", err)
	}
	tip, _ := j.TipHeight()
	if tip != 0 {
		t.Fatalf("tip %d want 0 after equal-work precious reorg prep", tip)
	}
}

func appendChainedHeaders(t *testing.T, j *store.HeaderJournal, g80 []byte, n int, bits uint32) {
	t.Helper()
	prevHash := pow.BlockHashLE(g80[:])
	for i := 0; i < n; i++ {
		h := append([]byte(nil), g80[:]...)
		copy(h[4:36], prevHash[:])
		h[76] ^= byte(i + 1)
		setHeaderBits(h, bits)
		if err := j.AppendHeaders([][]byte{h}); err != nil {
			t.Fatal(err)
		}
		prevHash = pow.BlockHashLE(h)
	}
}

func buildAltForkHeaders(g80 []byte, n int, bits uint32) [][]byte {
	out := make([][]byte, 0, n)
	prevHash := pow.BlockHashLE(g80[:])
	for i := 0; i < n; i++ {
		h := append([]byte(nil), g80[:]...)
		copy(h[4:36], prevHash[:])
		h[76] ^= byte(0xa0 + i)
		setHeaderBits(h, bits)
		out = append(out, h)
		prevHash = pow.BlockHashLE(h)
	}
	return out
}

func TestPrepareHeadersForConnect_marginalReorgDeferred(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	setHeaderBits(g80[:], testHardBits)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendChainedHeaders(t, j, g80[:], 100, testHardBits)
	alt := buildAltForkHeaders(g80[:], 101, testHardBits)
	decoded := make([]wire.DecodedHeader, len(alt))
	for i, h := range alt {
		decoded[i] = wire.DecodedHeader{Header80: h}
	}
	err = prepareHeadersForConnect(j, nil, decoded, nil)
	if err == nil || !strings.Contains(err.Error(), "fork deferred") {
		t.Fatalf("got %v", err)
	}
	tip, _ := j.TipHeight()
	if tip != 100 {
		t.Fatalf("tip %d want 100 unchanged", tip)
	}
}

func TestPrepareHeadersForConnect_forkProbeCalled(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	alt := buildAltForkHeaders(g80[:], 2, genesisHeaderBits(g80[:]))
	decoded := make([]wire.DecodedHeader, len(alt))
	for i, h := range alt {
		decoded[i] = wire.DecodedHeader{Header80: h}
	}
	var probed bool
	bs := &BlockStoreCtx{}
	bs.SetForkProbe(func(forkAt int64, _ [32]byte) {
		if forkAt != 0 {
			t.Fatalf("forkAt %d", forkAt)
		}
		probed = true
	})
	if err := prepareHeadersForConnect(j, nil, decoded, bs); err != nil {
		t.Fatal(err)
	}
	if !probed {
		t.Fatal("forkProbe not called")
	}
}

func TestApplyHeadersMessage_rejectsInvalidMarkedBlock(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	h1Hash := pow.BlockHashLE(h1)
	h2 := append([]byte(nil), g80[:]...)
	copy(h2[4:36], h1Hash[:])
	h2[76] ^= 0x22
	pol, err := store.LoadChainPolicy(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pol.AddInvalid(pow.BlockHashHex(h2)); err != nil {
		t.Fatal(err)
	}
	bs := &BlockStoreCtx{Policy: pol}
	pl, err := wire.EncodeHeadersPayload([]wire.DecodedHeader{{Header80: h2}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = ApplyHeadersMessage(j, nil, p, pl, time.Now().Unix(), bs)
	if err == nil || !strings.Contains(err.Error(), "marked invalid") {
		t.Fatalf("got %v", err)
	}
}

func TestPrepareHeadersForConnect_rejectsEqualWorkFork(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	h1b := append([]byte(nil), h1...)
	h1b[76] ^= 0x22
	err = prepareHeadersForConnect(j, nil, []wire.DecodedHeader{{Header80: h1b}}, nil)
	if err == nil || !strings.Contains(err.Error(), "insufficient chain work") {
		t.Fatalf("equal-work fork must not truncate, got %v", err)
	}
	tip, _ := j.TipHeight()
	if tip != 1 {
		t.Fatalf("tip %d want 1", tip)
	}
}

// Test-only fixture headers: a heavier fork that fails validation must leave the
// active header chain as it was, not truncated with the branch dropped.
func TestPrepareHeadersForConnect_invalidForkDoesNotTruncate(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	genHash := pow.BlockHashLE(g80[:])
	h1 := append([]byte(nil), g80[:]...)
	copy(h1[4:36], genHash[:])
	h1[76] ^= 0x11
	if err := j.AppendHeaders([][]byte{h1}); err != nil {
		t.Fatal(err)
	}
	h1b := append([]byte(nil), h1...)
	h1b[76] ^= 0x22
	h1bHash := pow.BlockHashLE(h1b)
	h2b := append([]byte(nil), h1b...)
	copy(h2b[4:36], h1bHash[:])
	h2b[76] ^= 0x33
	fork := []wire.DecodedHeader{{Header80: h1b}, {Header80: h2b}}
	calledAt := int64(-1)
	err = prepareHeadersForConnectValidated(j, nil, fork, nil, nil, func(forkAt int64) error {
		calledAt = forkAt
		return fmt.Errorf("test-only invalid branch")
	})
	if err == nil || !strings.Contains(err.Error(), "rejected before reorg") {
		t.Fatalf("got %v", err)
	}
	if calledAt != 0 {
		t.Fatalf("validator saw fork height %d want 0", calledAt)
	}
	tip, _ := j.TipHeight()
	have, _ := j.ReadHeaderAt(1)
	if tip != 1 || !bytes.Equal(have, h1) {
		t.Fatalf("active chain changed: tip %d", tip)
	}
}

func TestSkipHeadersAlreadyOnActiveChain_duplicateBatch(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendChainedHeaders(t, j, g80[:], 3, 0)
	decoded := journalRangeAsHeaders(t, j, 1, 3)
	got, err := skipHeadersAlreadyOnActiveChain(j, decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("duplicate batch should be dropped, leftover %d", len(got))
	}
}

func TestSkipHeadersAlreadyOnActiveChain_keepsNewSuffix(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendChainedHeaders(t, j, g80[:], 2, 0)
	tipHash, err := j.LastTipHash()
	if err != nil {
		t.Fatal(err)
	}
	h3 := append([]byte(nil), g80[:]...)
	copy(h3[4:36], tipHash[:])
	h3[76] ^= 0x77
	decoded := append(journalRangeAsHeaders(t, j, 1, 2), wire.DecodedHeader{Header80: h3})
	got, err := skipHeadersAlreadyOnActiveChain(j, decoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want only the new suffix, got %d", len(got))
	}
	if !bytes.Equal(got[0].Header80, h3) {
		t.Fatal("suffix mismatch")
	}
}

func TestApplyHeadersMessage_duplicateBatchNoReorg(t *testing.T) {
	dir := t.TempDir()
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	g80, err := pow.Header80FromParams(p)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), g80[:])
	if err != nil {
		t.Fatal(err)
	}
	appendChainedHeaders(t, j, g80[:], 2, 0)
	pl, err := wire.EncodeHeadersPayload(journalRangeAsHeaders(t, j, 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	n, partial, err := ApplyHeadersMessage(j, nil, p, pl, time.Now().Unix(), nil)
	if err != nil {
		t.Fatalf("duplicate headers: %v", err)
	}
	if n != 0 {
		t.Fatalf("count %d want 0", n)
	}
	if partial {
		t.Fatal("already-known window must not look like a wire-empty tip-caught reply")
	}
	if !ShouldRetryGetHeadersAfterKnownWindow(partial) {
		t.Fatal("already-known window must request another getheaders instead of aborting the peer")
	}
	if ShouldRetryGetHeadersAfterKnownWindow(true) {
		t.Fatal("wire-empty headers list must not retry as an already-known window")
	}
	tip, _ := j.TipHeight()
	if tip != 2 {
		t.Fatalf("tip %d want 2 (no equal-work reorg)", tip)
	}
}

func journalRangeAsHeaders(t *testing.T, j *store.HeaderJournal, from, to int64) []wire.DecodedHeader {
	t.Helper()
	var out []wire.DecodedHeader
	for h := from; h <= to; h++ {
		raw, err := j.ReadHeaderAt(h)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, wire.DecodedHeader{Header80: append([]byte(nil), raw...)})
	}
	return out
}
