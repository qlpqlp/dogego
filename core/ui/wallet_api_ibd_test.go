// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"

	"dogego/chain"
	"dogego/rpc"
	"dogego/wallet"
)

func TestSkipWalletInfoRPCWhenIdle(t *testing.T) {
	if skipWalletInfoRPC(StartConfig{}) {
		t.Fatal("empty config without IBD / lag must not skip getwalletinfo")
	}
}

func TestSkipWalletInfoRPCLargeConnectLag(t *testing.T) {
	cfg := StartConfig{
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{ContiguousRaw: 10_000, ChainActive: 100}
		},
	}
	if !skipWalletInfoRPC(cfg) {
		t.Fatal("expected skip when connect lag > 64")
	}
}

func TestSkipWalletInfoRPCCaughtUp(t *testing.T) {
	cfg := StartConfig{
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{ContiguousRaw: 200, ChainActive: 199}
		},
	}
	if skipWalletInfoRPC(cfg) {
		t.Fatal("expected getwalletinfo allowed when lag is small and not IBD")
	}
}

func TestWalletAPIEnvelopeSkipsGetWalletInfoDuringConnectLag(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	want := w.Address()
	if want == "" {
		t.Fatal("expected wallet address")
	}
	var rpcCalls atomic.Int32
	cfg := StartConfig{
		Wallet:  w,
		Network: "testnet",
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{ContiguousRaw: 50_000, ChainActive: 100}
		},
		RPCInvoke: func(method string, params []json.RawMessage) map[string]interface{} {
			rpcCalls.Add(1)
			t.Fatalf("unexpected RPC %s during connect-lag wallet envelope", method)
			return nil
		},
	}
	out := walletAPIEnvelope(cfg)
	if out["enabled"] != true {
		t.Fatalf("enabled=%#v", out["enabled"])
	}
	if got, _ := out["address"].(string); got != want {
		t.Fatalf("address=%q want %q", got, want)
	}
	if rpcCalls.Load() != 0 {
		t.Fatalf("rpc calls=%d", rpcCalls.Load())
	}
}

func TestWalletAddrPrefersDefaultAddress(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	w, err := wallet.LoadOrCreate(filepath.Join(t.TempDir(), "wallet.json"), p.PubkeyHashAddrID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.CloseTxDB)
	if got := walletAddr(w); got != w.DefaultAddress() || got == "" {
		t.Fatalf("walletAddr=%q default=%q", got, w.DefaultAddress())
	}
	if walletAddr(nil) != "" {
		t.Fatal("nil wallet must return empty address")
	}
}
