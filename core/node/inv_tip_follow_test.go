// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

func resetInvTipFollowStateForTest() {
	lastInvTipFollowUnixNano.Store(0)
	clearUnknownAnnouncedHash()
	resetDedicatedEmptyHeadersPoll()
	resetInvTipFollowPeers()
}

func TestMaybeTipFollowGetHeadersFromInv(t *testing.T) {
	resetInvTipFollowStateForTest()
	dir := t.TempDir()
	gen := mainnetGenesisHeader80(t)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), gen)
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	knownHash := pow.BlockHashLE(gen)

	plKnown, err := wire.EncodeInvPayload([]wire.InvEntry{{Type: wire.InvTypeBlock, Hash: knownHash}})
	if err != nil {
		t.Fatal(err)
	}
	if MaybeTipFollowGetHeadersFromInv(nil, j, p, plKnown) {
		t.Fatal("known block inv must not tip-follow")
	}

	plUnk, err := wire.EncodeInvPayload([]wire.InvEntry{{Type: wire.InvTypeBlock, Hash: [32]byte{0xab}}})
	if err != nil {
		t.Fatal(err)
	}
	if MaybeTipFollowGetHeadersFromInv(nil, j, p, plUnk) {
		t.Fatal("nil writer must return false")
	}

	wantStop := [32]byte{0xab}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	w := NewMsgWriter(c1, p.Magic)
	type gotMsg struct {
		cmd string
		pl  []byte
		err string
	}
	got := make(chan gotMsg, 1)
	go func() {
		_ = c2.SetReadDeadline(time.Now().Add(3 * time.Second))
		cmd, pl, err := wire.ReadMessage(c2, p.Magic)
		if err != nil {
			got <- gotMsg{err: err.Error()}
			return
		}
		got <- gotMsg{cmd: cmd, pl: pl}
	}()
	resetInvTipFollowStateForTest()
	if !MaybeTipFollowGetHeadersFromInv(w, j, p, plUnk) {
		t.Fatal("unknown block inv must send getheaders immediately (mining tip-follow)")
	}
	select {
	case msg := <-got:
		if msg.err != "" {
			t.Fatal(msg.err)
		}
		if msg.cmd != "getheaders" {
			t.Fatalf("got %q want getheaders", msg.cmd)
		}
		dec, err := wire.DecodeGetHeaders(msg.pl)
		if err != nil {
			t.Fatal(err)
		}
		if dec.HashStop != wantStop {
			t.Fatalf("HashStop=%x want announced inv hash %x (Core GETHEADERS locator, inv.hash)", dec.HashStop, wantStop)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for inv tip-follow getheaders")
	}
}

func TestMarkPeerAheadFromUnknownInv(t *testing.T) {
	dir := t.TempDir()
	gen := mainnetGenesisHeader80(t)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), gen)
	if err != nil {
		t.Fatal(err)
	}
	params, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	bs := NewBlockStoreCtx(j, nil, params, nil, nil, nil)
	plUnk, err := wire.EncodeInvPayload([]wire.InvEntry{{Type: wire.InvTypeBlock, Hash: [32]byte{0xab}}})
	if err != nil {
		t.Fatal(err)
	}
	if !MarkPeerAheadFromUnknownInv(nil, bs, "", j, plUnk) {
		t.Fatal("unknown block inv must mark the network ahead of local headers")
	}
	if bs.NetworkHeaderHeight() < 1 {
		t.Fatalf("network height %d want >=1", bs.NetworkHeaderHeight())
	}
	known := pow.BlockHashLE(gen)
	plKnown, err := wire.EncodeInvPayload([]wire.InvEntry{{Type: wire.InvTypeBlock, Hash: known}})
	if err != nil {
		t.Fatal(err)
	}
	if MarkPeerAheadFromUnknownInv(nil, bs, "", j, plKnown) {
		t.Fatal("known genesis inv must not bump advertised height")
	}
}

func TestContinueGetHeadersAfterInbound(t *testing.T) {
	toward, poll := ContinueGetHeadersAfterInbound(0, true, nil)
	if toward || poll {
		t.Fatal("wire-empty headers list means this peer has nothing past the locator")
	}
	toward, poll = ContinueGetHeadersAfterInbound(0, false, nil)
	if toward || !poll {
		t.Fatal("already-known 2000 window must poll the next getheaders")
	}
	toward, poll = ContinueGetHeadersAfterInbound(2000, false, nil)
	if toward || !poll {
		t.Fatal("full 2000 batch must request the next window")
	}
	toward, poll = ContinueGetHeadersAfterInbound(1, true, nil)
	if toward || poll {
		t.Fatal("sendheaders 1-header that applied must not extra-poll")
	}
	orphan := errors.New("headers: batch does not extend local tip or known ancestor: missing")
	toward, poll = ContinueGetHeadersAfterInbound(0, false, orphan)
	if !toward || poll {
		t.Fatal("orphan sendheaders must getheaders toward the announced hash")
	}
}

func TestAnnouncedTipHashStopUsedOnPoll(t *testing.T) {
	resetInvTipFollowStateForTest()
	dir := t.TempDir()
	gen := mainnetGenesisHeader80(t)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), gen)
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := encodeTopUpGetHeaders(j, p)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := wire.DecodeGetHeaders(pl)
	if err != nil {
		t.Fatal(err)
	}
	var zero [32]byte
	if dec.HashStop != zero {
		t.Fatalf("no announcement: HashStop=%x want zero", dec.HashStop)
	}
	announced := [32]byte{0xcd, 0xef}
	noteUnknownAnnouncedHash(announced)
	pl, err = encodeTopUpGetHeaders(j, p)
	if err != nil {
		t.Fatal(err)
	}
	dec, err = wire.DecodeGetHeaders(pl)
	if err != nil {
		t.Fatal(err)
	}
	if dec.HashStop != announced {
		t.Fatalf("HashStop=%x want last unknown announced tip %x", dec.HashStop, announced)
	}
	clearUnknownAnnouncedHash()
	pl, err = encodeTopUpGetHeaders(j, p)
	if err != nil {
		t.Fatal(err)
	}
	dec, err = wire.DecodeGetHeaders(pl)
	if err != nil {
		t.Fatal(err)
	}
	if dec.HashStop != zero {
		t.Fatalf("cleared announcement: HashStop=%x want zero", dec.HashStop)
	}
}

func TestPollLivePeerGetHeadersWritesGetheaders(t *testing.T) {
	resetInvTipFollowStateForTest()
	if HeaderTipFollowPollInterval() != headerTopUpNearTip {
		t.Fatalf("mining tip-follow poll must be %s, got %s", headerTopUpNearTip, HeaderTipFollowPollInterval())
	}
	if !ShouldPollHeadersOnLivePeer(false) {
		t.Fatal("primary must poll getheaders when dedicated header peer is idle")
	}
	if !ShouldPollHeadersOnLivePeer(true) {
		t.Fatal("live peers must keep getheaders while a dedicated header peer runs (btcd/ltcd mesh + MemeTracker)")
	}
	if err := PollLivePeerGetHeaders(nil, nil, chain.Params{}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	gen := mainnetGenesisHeader80(t)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), gen)
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	w := NewMsgWriter(c1, p.Magic)
	got := make(chan string, 1)
	go func() {
		_ = c2.SetReadDeadline(time.Now().Add(3 * time.Second))
		cmd, _, err := wire.ReadMessage(c2, p.Magic)
		if err != nil {
			got <- "err:" + err.Error()
			return
		}
		got <- cmd
	}()
	if err := PollLivePeerGetHeaders(w, j, p); err != nil {
		t.Fatal(err)
	}
	select {
	case cmd := <-got:
		if cmd != "getheaders" {
			t.Fatalf("got %q want getheaders", cmd)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for tip-follow getheaders write")
	}
}

func TestGetheadersHashStopForPeerSkipsUnserved(t *testing.T) {
	announced := [32]byte{0xee, 0xff}
	if got := getheadersHashStopForPeer(announced, false); got != announced {
		t.Fatalf("first ask must use announced hashStop %x got %x", announced, got)
	}
	var zero [32]byte
	if got := getheadersHashStopForPeer(announced, true); got != zero {
		t.Fatalf("after empty on this peer HashStop must be zero, got %x", got)
	}
}

func TestInvTipFollowReachesEveryPeer(t *testing.T) {
	resetInvTipFollowStateForTest()
	dir := t.TempDir()
	gen := mainnetGenesisHeader80(t)
	j, err := store.OpenHeaderJournal(filepath.Join(dir, "headers.bin"), gen)
	if err != nil {
		t.Fatal(err)
	}
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	plUnk, err := wire.EncodeInvPayload([]wire.InvEntry{{Type: wire.InvTypeBlock, Hash: [32]byte{0xab}}})
	if err != nil {
		t.Fatal(err)
	}
	c1, s1 := net.Pipe()
	c2, s2 := net.Pipe()
	defer c1.Close()
	defer s1.Close()
	defer c2.Close()
	defer s2.Close()
	w1 := NewMsgWriter(c1, p.Magic)
	w2 := NewMsgWriter(c2, p.Magic)
	w1.PeerAddr = "10.1.0.1:22556"
	w2.PeerAddr = "10.1.0.2:22556"
	read := func(c net.Conn) <-chan string {
		ch := make(chan string, 1)
		go func() {
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			cmd, _, err := wire.ReadMessage(c, p.Magic)
			if err != nil {
				ch <- err.Error()
				return
			}
			ch <- cmd
		}()
		return ch
	}
	g1 := read(s1)
	g2 := read(s2)
	if !MaybeTipFollowGetHeadersFromInv(w1, j, p, plUnk) {
		t.Fatal("first peer must get getheaders")
	}
	if !MaybeTipFollowGetHeadersFromInv(w2, j, p, plUnk) {
		t.Fatal("second peer must get getheaders in the same 500ms window")
	}
	if cmd := <-g1; cmd != "getheaders" {
		t.Fatalf("peer 1 got %q", cmd)
	}
	if cmd := <-g2; cmd != "getheaders" {
		t.Fatalf("peer 2 got %q", cmd)
	}
}

func TestEmptyHeadersDoesNotClearAnnouncedHash(t *testing.T) {
	resetInvTipFollowStateForTest()
	announced := [32]byte{0x11, 0x22}
	noteUnknownAnnouncedHash(announced)
	if !outstandingUnknownAnnounced() {
		t.Fatal("want outstanding announced hash")
	}
	if announcedTipHashStop(nil) != announced {
		t.Fatal("empty reply on one peer must keep hashLastUnknownBlock for the mesh")
	}
}
