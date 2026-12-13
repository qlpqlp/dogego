// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"
)

func TestInboundHeadersLocalDiskFullIsNotMisbehavior(t *testing.T) {
	full := errors.New(`write C:\dogedata\mainnet\headers\seg\0006440000.bin.tmp: There is not enough space on the disk.`)
	if _, _, mis := InboundHeadersErrorPolicy(full); mis {
		t.Fatal("local disk-full write must not penalize the peer")
	}
	wrapped := fmt.Errorf("headers: %w", &fs.PathError{Op: "write", Path: "x.tmp", Err: errors.New("io")})
	if _, _, mis := InboundHeadersErrorPolicy(wrapped); mis {
		t.Fatal("wrapped local path error must not penalize the peer")
	}
	if isMisbehaviorBlockError(full) {
		t.Fatal("local disk-full block store must not penalize the peer")
	}
}

func TestInboundHeadersErrorPolicy(t *testing.T) {
	retry, pause, mis := InboundHeadersErrorPolicy(fmt.Errorf("headers: rewound journal to height 371336 after auxpow/legacy mismatch (retry getheaders)"))
	if !retry || pause || mis {
		t.Fatalf("rewind retry: retry=%v pause=%v mis=%v", retry, pause, mis)
	}
	retry, pause, mis = InboundHeadersErrorPolicy(errors.New("header batch index 0: legacy scrypt header after auxpow activation"))
	if retry || !pause || mis {
		t.Fatalf("auxpow peer: retry=%v pause=%v mis=%v", retry, pause, mis)
	}
	retry, pause, mis = InboundHeadersErrorPolicy(errors.New("header 3: bad prev"))
	if retry || !pause || mis {
		t.Fatalf("bad prev: retry=%v pause=%v mis=%v", retry, pause, mis)
	}
	retry, pause, mis = InboundHeadersErrorPolicy(errors.New("headers: fork rejected (insufficient chain work)"))
	if retry || pause || !mis {
		t.Fatalf("fork reject: retry=%v pause=%v mis=%v", retry, pause, mis)
	}
	retry, pause, mis = InboundHeadersErrorPolicy(errors.New("headers: fork deferred (marginal chain work +1; need >5 to reorg)"))
	if retry || pause || mis {
		t.Fatalf("marginal reorg: retry=%v pause=%v mis=%v", retry, pause, mis)
	}
	retry, pause, mis = InboundHeadersErrorPolicy(errors.New("headers: fork from genesis while local tip height 2977338"))
	if retry || !pause || mis {
		t.Fatalf("fork from genesis: retry=%v pause=%v mis=%v (btcd rotates peer, no ban)", retry, pause, mis)
	}
	orphan := errors.New("headers: batch does not extend local tip or known ancestor: hash not found")
	if !IsOrphanHeaderAnnouncement(orphan) {
		t.Fatal("orphan sendheaders must be detected")
	}
	retry, pause, mis = InboundHeadersErrorPolicy(orphan)
	if retry || pause || mis {
		t.Fatalf("orphan sendheaders must not ban or rotate: retry=%v pause=%v mis=%v", retry, pause, mis)
	}
}

func TestShouldTryNextHeaderSyncPeer(t *testing.T) {
	if !shouldTryNextHeaderSyncPeer(fmt.Errorf("headers: rewound journal to height 1 (retry getheaders)")) {
		t.Fatal("rewind retry")
	}
	if !shouldTryNextHeaderSyncPeer(errors.New("legacy scrypt header after auxpow")) {
		t.Fatal("auxpow peer")
	}
	if shouldTryNextHeaderSyncPeer(errors.New("headers: fork rejected (insufficient chain work)")) {
		t.Fatal("fork reject should stop")
	}
}
