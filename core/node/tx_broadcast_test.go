// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"testing"
	"time"

	"dogego/mempool"
	"dogego/wire"
)

func testBroadcastRaw(t *testing.T) ([]byte, string) {
	t.Helper()
	tx := &wire.Tx{
		Version: 1,
		Vin:     []wire.TxIn{{Sequence: 0xffffffff}},
		Vout:    []wire.TxOut{{Value: 1_0000_0000, PkScript: []byte{0x51}}},
	}
	raw, err := tx.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw, mempool.TxIDDisplayHex(tx.TxHash())
}

func TestTxBroadcastRetriesWhenRelayPeerDrops(t *testing.T) {
	raw, txid := testBroadcastRaw(t)
	now := time.Unix(1_700_000_000, 0)
	var peers []string
	var dials int
	var announced int
	k := newTxBroadcastKeeper(nil, func([]byte) error {
		announced++
		return nil
	}, func() []string {
		return append([]string(nil), peers...)
	}, func() { dials++ })
	k.now = func() time.Time { return now }

	k.NoteLocal(raw)
	k.NoteLocal(raw)
	if !k.HasPending() {
		t.Fatal("expected pending send")
	}
	k.tick()
	if dials != 1 {
		t.Fatalf("dials=%d, want 1 when no relay peers are up", dials)
	}
	if announced != 0 {
		t.Fatalf("announced=%d with zero peers", announced)
	}

	peers = []string{"a:22556"}
	now = now.Add(time.Second)
	k.tick()
	if announced != 1 {
		t.Fatalf("announced=%d, want the first live peer", announced)
	}
	now = now.Add(time.Second)
	k.tick()
	if announced != 1 {
		t.Fatalf("announced=%d, same peer was announced again inside the interval", announced)
	}

	peers = nil
	now = now.Add(time.Second)
	k.tick()
	if dials < 2 {
		t.Fatalf("dials=%d, want another dial after the relay peer dropped", dials)
	}

	peers = []string{"b:22556"}
	now = now.Add(time.Second)
	k.tick()
	if announced != 2 {
		t.Fatalf("announced=%d, want the replacement peer", announced)
	}

	k.NoteFetched(txid)
	if k.HasPending() {
		t.Fatal("fetched tx should leave the broadcast queue")
	}
	now = now.Add(txBroadcastFastInterval)
	k.tick()
	if announced != 2 {
		t.Fatalf("announced=%d after getdata", announced)
	}
}

func TestTxBroadcastStopsWhenTxLeavesMempool(t *testing.T) {
	raw, txid := testBroadcastRaw(t)
	pool := mempool.New(1 << 20)
	if err := pool.Add(raw); err != nil {
		t.Fatal(err)
	}
	k := newTxBroadcastKeeper(pool, func([]byte) error { return nil }, func() []string {
		return []string{"a:22556", "b:22556"}
	}, func() {})
	k.NoteLocal(raw)
	if !pool.RemoveByTxID(txid) {
		t.Fatal("test tx was not in the mempool")
	}
	k.tick()
	if k.HasPending() {
		t.Fatal("tx that left the mempool should stop being announced")
	}
}

func TestEvictSkipsRelayPeersWhileWalletTxPending(t *testing.T) {
	raw, _ := testBroadcastRaw(t)
	k := newTxBroadcastKeeper(nil, nil, nil, nil)
	k.NoteLocal(raw)
	pm := &PeerMgr{sessions: map[string]*peerLink{
		"idle:22556": {addr: "idle:22556", since: time.Now().Add(-time.Hour), lastRecv: time.Now().Add(-time.Hour)},
	}}
	pm.SetTxBroadcast(k)
	if n := pm.EvictStaleRelayPeers(); n != 0 {
		t.Fatalf("evicted %d relay peer(s) while a wallet tx was still waiting to broadcast", n)
	}
	if _, ok := pm.sessions["idle:22556"]; !ok {
		t.Fatal("relay peer was dropped while a wallet send was pending")
	}
}
