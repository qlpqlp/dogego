// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"dogego/chain"
	"dogego/wire"
)

// Test-only fixtures: control-plane checks for the tip-follow fixes. No chain data.

func TestPeerAcceptsMempoolRequestRequiresNodeBloom(t *testing.T) {
	if peerAcceptsMempoolRequest(nil) {
		t.Fatal("nil version must not be asked for mempool")
	}
	if peerAcceptsMempoolRequest(&wire.DecodedVersion{Services: chain.ServiceNetwork}) {
		t.Fatal("NODE_NETWORK only: Core disconnects on mempool, must skip")
	}
	if peerAcceptsMempoolRequest(&wire.DecodedVersion{Services: 1025}) {
		t.Fatal("NODE_NETWORK|NODE_NETWORK_LIMITED (live 37.27.25.68) must skip")
	}
	if !peerAcceptsMempoolRequest(&wire.DecodedVersion{Services: chain.ServiceNetwork | chain.ServiceBloom}) {
		t.Fatal("NODE_BLOOM peer should be asked")
	}
}

func TestRelaySessionDroppedEarly(t *testing.T) {
	now := time.Now()
	since := now.Add(-2 * time.Second)
	if !relaySessionDroppedEarly(since, false, io.EOF, now) {
		t.Fatal("EOF 2s after connect with nothing served is an early drop")
	}
	if relaySessionDroppedEarly(since, true, io.EOF, now) {
		t.Fatal("peer that served headers/blocks is not an early drop")
	}
	if relaySessionDroppedEarly(now.Add(-relayEarlyDropWindow-time.Second), false, io.EOF, now) {
		t.Fatal("close after the window is a normal session end")
	}
	var to net.Error = timeoutNetErr{}
	if relaySessionDroppedEarly(since, false, to, now) {
		t.Fatal("read deadline is not a drop")
	}
	if relaySessionDroppedEarly(since, false, nil, now) {
		t.Fatal("nil error is not a drop")
	}
}

type timeoutNetErr struct{}

func (timeoutNetErr) Error() string   { return "i/o timeout" }
func (timeoutNetErr) Timeout() bool   { return true }
func (timeoutNetErr) Temporary() bool { return true }

func TestNoteEarlyDisconnectEscalatesAndResets(t *testing.T) {
	s := NewBlockPeerScorer()
	addr := "203.0.113.9:22556"
	cd1 := s.NoteEarlyDisconnect(addr)
	if cd1 != blockPeerCooldownEarlyDrop {
		t.Fatalf("first early drop cooldown %s, want %s", cd1, blockPeerCooldownEarlyDrop)
	}
	cd2 := s.NoteEarlyDisconnect(addr)
	if cd2 != 2*blockPeerCooldownEarlyDrop {
		t.Fatalf("second early drop cooldown %s, want %s", cd2, 2*blockPeerCooldownEarlyDrop)
	}
	for i := 0; i < 10; i++ {
		s.NoteEarlyDisconnect(addr)
	}
	if got := s.NoteEarlyDisconnect(addr); got != blockPeerCooldownEarlyDrop<<blockPeerEarlyDropMaxShift {
		t.Fatalf("cooldown must cap at %s, got %s", blockPeerCooldownEarlyDrop<<blockPeerEarlyDropMaxShift, got)
	}
	if !s.InCooldown(addr) {
		t.Fatal("peer must be in cooldown after early drops")
	}
	s.NoteHeadersDelivered(addr, 1)
	if s.InCooldown(addr) || s.EarlyDrops(addr) != 0 {
		t.Fatal("a delivered header clears the early-drop streak and cooldown")
	}
	if got := s.NoteEarlyDisconnect(addr); got != blockPeerCooldownEarlyDrop {
		t.Fatalf("streak reset: next cooldown %s, want base %s", got, blockPeerCooldownEarlyDrop)
	}
}

func TestPickOutboundDialBatchSkipsCoolingPeers(t *testing.T) {
	pm := &PeerMgr{params: mainnetParamsForTest(t), sessions: map[string]*peerLink{}}
	pm.blockScorer = NewBlockPeerScorer()
	pm.addrs = NewAddrBook()
	hot := "198.51.100.1:22556"
	cold := "198.51.100.2:22556"
	pm.addrs.NoteSuccess(hot)
	pm.addrs.NoteSuccess(cold)
	pm.blockScorer.NoteEarlyDisconnect(cold)
	got := pm.pickOutboundDialBatch(2)
	for _, a := range got {
		if a == cold {
			t.Fatalf("cooling peer must not be redialed while other candidates exist: %v", got)
		}
	}
	if len(got) != 1 || got[0] != hot {
		t.Fatalf("expected only %s, got %v", hot, got)
	}
	// Every candidate cooling: still dial one so the mesh is never empty.
	pm.blockScorer.NoteEarlyDisconnect(hot)
	got = pm.pickOutboundDialBatch(2)
	if len(got) != 1 {
		t.Fatalf("all cooling: expected exactly one fallback dial, got %v", got)
	}
}

// TestMsgWriterReadResumesAfterDeadline wires the resumable reader through MsgWriter
// on a real pipe: a block frame trickled across several 200ms-style deadlines must
// arrive intact instead of surfacing as "bad magic" on the next read.
func TestMsgWriterReadResumesAfterDeadline(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()
	magic := mainnetParamsForTest(t).Magic
	payload := bytes.Repeat([]byte{0x42}, 20000)
	var frame bytes.Buffer
	if err := wire.WriteMessage(&frame, magic, "block", payload); err != nil {
		t.Fatal(err)
	}
	data := frame.Bytes()
	go func() {
		for i := 0; i < len(data); i += 1000 {
			end := i + 1000
			if end > len(data) {
				end = len(data)
			}
			if _, err := srv.Write(data[i:end]); err != nil {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	mw := NewMsgWriter(cli, magic)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = cli.SetReadDeadline(time.Now().Add(time.Millisecond))
		cmd, pl, err := mw.ReadMessage()
		if err != nil {
			if isNetTimeout(err) {
				continue
			}
			t.Fatalf("read: %v", err)
		}
		if cmd != "block" || !bytes.Equal(pl, payload) {
			t.Fatalf("frame corrupted: cmd=%q len=%d", cmd, len(pl))
		}
		return
	}
	t.Fatal("block frame never completed")
}

func TestMsgWriterReadMessageNilConn(t *testing.T) {
	mw := NewMsgWriter(nil, mainnetParamsForTest(t).Magic)
	if _, _, err := mw.ReadMessage(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("nil conn read should report closed, got %v", err)
	}
}

func mainnetParamsForTest(t *testing.T) chain.Params {
	t.Helper()
	p, err := chain.ParamsFor(chain.MainnetDogecoin)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
