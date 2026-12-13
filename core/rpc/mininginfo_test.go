// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/binary"
	"math/big"
	"testing"
	"time"

	"dogego/chain"
	"dogego/mempool"
	"dogego/pow"
)

func TestExecGetMiningInfoPrefersNetworkHashPS(t *testing.T) {
	ResetIBDExitLatchForTests()
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	tipHash := pow.BlockHashLE(g80[:])
	var h1 [80]byte
	copy(h1[0:4], g80[0:4])
	copy(h1[4:36], tipHash[:])
	copy(h1[36:68], g80[36:68])
	binary.LittleEndian.PutUint32(h1[68:72], binary.LittleEndian.Uint32(g80[68:72])+120)
	copy(h1[72:76], g80[72:76])
	binary.LittleEndian.PutUint32(h1[76:80], binary.LittleEndian.Uint32(g80[76:80])+1)
	j := &memJournal{tip: 1, best: "x", gen: "y", count: 2, hdrs: [][]byte{append([]byte(nil), g80[:]...), h1[:]}}
	// Without CumulativeChainWork wired, getmininginfo uses the tip-difficulty
	// heuristic (Core-like when nethash is unavailable), not a fresh window walk.
	bitsU := binary.LittleEndian.Uint32(h1[72:76])
	diff, err := pow.DifficultyFromCompact(bitsU)
	if err != nil {
		t.Fatal(err)
	}
	wantHeuristic := diff * float64(1<<32) / 60.0
	res, code2, msg2 := execGetMiningInfo(j, mempool.New(0), nil, nil, "test", nil, 0)
	if code2 != 0 || msg2 != "" {
		t.Fatalf("mininginfo code=%d msg=%q", code2, msg2)
	}
	got := res["networkhashps"].(float64)
	if got != wantHeuristic {
		t.Fatalf("networkhashps heuristic got %v want %v", got, wantHeuristic)
	}

	// Fresh tip time so -maxtipage does not keep the node in IBD (which forces the heuristic).
	now := time.Now().Unix()
	binary.LittleEndian.PutUint32(h1[68:72], uint32(now))
	j = &memJournal{tip: 1, best: "x", gen: "y", count: 2, hdrs: [][]byte{append([]byte(nil), g80[:]...), h1[:]}}
	paths := &DataPaths{
		SyncSnapshot: func() SyncSnapshot {
			return SyncSnapshot{Headers: 1, ContiguousRaw: 1, ChainActive: 1}
		},
		MaxTipAgeSec:        chain.DefaultMaxTipAge,
		ChainWorkCacheReady: func() bool { return true },
		CumulativeChainWork: func(through int64) (*big.Int, bool) {
			w, err := cumulativeChainworkBig(j, through)
			if err != nil {
				return nil, false
			}
			return w, true
		},
	}
	wantPS, code, msg := execGetNetworkHashPS(j, nil, paths, chain.RebootTestnet, nil)
	if code != 0 || msg != "" {
		t.Fatalf("getnetworkhashps code=%d msg=%q", code, msg)
	}
	res2, code3, msg3 := execGetMiningInfo(j, mempool.New(0), nil, nil, "test", paths, 0)
	if code3 != 0 || msg3 != "" {
		t.Fatalf("mininginfo+paths code=%d msg=%q", code3, msg3)
	}
	got2 := res2["networkhashps"].(float64)
	if got2 != wantPS.(float64) {
		t.Fatalf("networkhashps via paths got %v want %v", got2, wantPS)
	}
}

func TestExecGetMiningInfoTestnetByChainName(t *testing.T) {
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	j := &memJournal{tip: 0, best: "x", gen: "y", count: 1, hdrs: [][]byte{append([]byte(nil), g80[:]...)}}
	for _, tc := range []struct {
		chain string
		want  bool
	}{
		{"test", true},
		{"testnet", true},
		{"main", false},
		{"mainnet", false},
	} {
		res, code, msg := execGetMiningInfo(j, nil, nil, nil, tc.chain, nil, 0)
		if code != 0 || msg != "" {
			t.Fatalf("chain %q code=%d msg=%q", tc.chain, code, msg)
		}
		if res["testnet"].(bool) != tc.want {
			t.Fatalf("chain %q testnet got %v want %v", tc.chain, res["testnet"], tc.want)
		}
	}
}

func TestExecGetMiningInfoNetworkActiveFromPaths(t *testing.T) {
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	j := &memJournal{tip: 0, best: "x", gen: "y", count: 1, hdrs: [][]byte{append([]byte(nil), g80[:]...)}}
	paths := &DataPaths{NetworkActive: func() bool { return false }}
	res, code, msg := execGetMiningInfo(j, nil, nil, nil, "main", paths, 0)
	if code != 0 || msg != "" {
		t.Fatalf("code=%d msg=%q", code, msg)
	}
	if res["networkactive"].(bool) != false {
		t.Fatalf("networkactive got %v", res["networkactive"])
	}
	res2, code2, msg2 := execGetMiningInfo(j, nil, nil, nil, "main", nil, 0)
	if code2 != 0 || msg2 != "" {
		t.Fatalf("code=%d msg=%q", code2, msg2)
	}
	if res2["networkactive"].(bool) != true {
		t.Fatalf("networkactive default got %v", res2["networkactive"])
	}
}

func TestExecGetMiningInfoBlockMaxWeight(t *testing.T) {
	g80, err := pow.Header80()
	if err != nil {
		t.Fatal(err)
	}
	j := &memJournal{tip: 0, best: "x", gen: "y", count: 1, hdrs: [][]byte{append([]byte(nil), g80[:]...)}}
	res, code, msg := execGetMiningInfo(j, nil, nil, nil, "main", nil, 3_000_000)
	if code != 0 || msg != "" {
		t.Fatalf("code=%d msg=%q", code, msg)
	}
	if int(res["weightlimit"].(int)) != 3_000_000 {
		t.Fatalf("weightlimit %#v", res["weightlimit"])
	}
}
