// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"testing"

	"dogego/rpc"
)

func TestWalletSendSyncBlockAllowsOneBlockTipGap(t *testing.T) {
	cfg := StartConfig{
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{
				Headers:       6_413_376,
				ContiguousRaw: 6_413_376,
				ChainActive:   6_413_375,
			}
		},
	}
	if msg := walletSendSyncBlock(cfg); msg != "" {
		t.Fatalf("one-block connect gap must allow send, got %q", msg)
	}
}

func TestWalletSendSyncBlockAllowsFewBlocks(t *testing.T) {
	cfg := StartConfig{
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{
				Headers:       6_413_376,
				ContiguousRaw: 6_413_372,
				ChainActive:   6_413_370,
			}
		},
	}
	if msg := walletSendSyncBlock(cfg); msg != "" {
		t.Fatalf("a few blocks behind must allow send, got %q", msg)
	}
}

// A tip race of a couple of hundred blocks (slow peers, no inbound) keeps the
// wallet usable, the way Core's wallet stays open while the node catches up.
func TestWalletSendSyncBlockAllowsSlowPeerLag(t *testing.T) {
	cfg := StartConfig{
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{
				Headers:       6_413_376,
				ContiguousRaw: 6_413_200,
				ChainActive:   6_413_200,
			}
		},
	}
	if msg := walletSendSyncBlock(cfg); msg != "" {
		t.Fatalf("a few hundred blocks behind must allow send, got %q", msg)
	}
}

func TestWalletSendSyncBlockRefusesInitialBlockDownload(t *testing.T) {
	cfg := StartConfig{
		SyncSnapshot: func() rpc.SyncSnapshot {
			return rpc.SyncSnapshot{
				Headers:       6_413_376,
				ContiguousRaw: 6_400_000,
				ChainActive:   6_400_000,
			}
		},
	}
	if msg := walletSendSyncBlock(cfg); msg == "" {
		t.Fatal("initial block download must keep send off")
	}
}
