// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"net"
	"sync"
	"time"

	"dogego/applog"
	"dogego/wire"
)

// p2pWriteTimeout caps a single outbound frame. After sleep/hibernate, half-open
// TCP writes otherwise block the primary read loop for minutes (no INV, no getheaders).
const p2pWriteTimeout = 5 * time.Second

// MsgWriter serializes P2P frame writes on one connection. The read loop, block
// fetch, and JSON-RPC relay may all write; TCP requires ordered non-interleaved frames.
type MsgWriter struct {
	mu    sync.Mutex
	conn  net.Conn
	magic [4]byte
	// PeerAddr is the remote host:port (for getpeerinfo last_block / last_transaction).
	PeerAddr string
	// msgStats counts outbound bytes per command (Core getpeerinfo bytessent_per_msg).
	msgStats *peerMsgStats
	// onSent runs after a successful outbound frame (Core getpeerinfo lastsend).
	onSent func()
	// rd owns the inbound byte stream. It keeps a half-read frame across read
	// deadline timeouts, so poll-style reads never desync the wire (see wire.MsgReader).
	rd *wire.MsgReader
}

// NewMsgWriter wraps an established P2P connection (post-handshake).
func NewMsgWriter(c net.Conn, magic [4]byte) *MsgWriter {
	w := &MsgWriter{conn: c, magic: magic}
	if c != nil {
		w.rd = wire.NewMsgReader(c)
	}
	return w
}

// Conn returns the underlying connection for deadlines. Read frames through
// ReadMessage, not wire.ReadMessage(Conn()), so a timed-out partial frame resumes.
func (w *MsgWriter) Conn() net.Conn { return w.conn }

// ReadMessage reads the next inbound frame on this link. The caller sets the read
// deadline on Conn(); a timeout returns the net.Error and the partial frame is
// kept for the next call.
func (w *MsgWriter) ReadMessage() (string, []byte, error) {
	if w == nil || w.rd == nil {
		return "", nil, net.ErrClosed
	}
	return w.rd.ReadMessage(w.magic)
}

// PushBackMessage re-queues a frame another consumer read on this link.
func (w *MsgWriter) PushBackMessage(cmd string, payload []byte) {
	if w != nil && w.rd != nil {
		w.rd.PushBack(cmd, payload)
	}
}

// Write sends one P2P message (header + payload).
func (w *MsgWriter) Write(cmd string, payload []byte) error {
	return w.WriteTimeout(cmd, payload, p2pWriteTimeout)
}

// ibdGetDataWriteTimeout is how long a getdata may block the read loop.
// The full 5s frame timeout froze body IBD: one wedged send held the peer
// goroutine, no blocks were read, and that link delivered about one message
// every 5 seconds (0.2 blk/s) instead of a burst.
const ibdGetDataWriteTimeout = 200 * time.Millisecond

// WriteTimeout is Write with a caller-chosen send deadline.
func (w *MsgWriter) WriteTimeout(cmd string, payload []byte, timeout time.Duration) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if timeout <= 0 {
		timeout = p2pWriteTimeout
	}
	if w.conn != nil {
		_ = w.conn.SetWriteDeadline(time.Now().Add(timeout))
	}
	err := wire.WriteMessage(w.conn, w.magic, cmd, payload)
	if w.conn != nil {
		_ = w.conn.SetWriteDeadline(time.Time{})
	}
	if err == nil {
		if w.msgStats != nil {
			w.msgStats.addSent(cmd, p2pFrameBytes(len(payload)))
		}
		if w.onSent != nil {
			w.onSent()
		}
		applog.Trace("netmsg", "send cmd="+cmd+" bytes="+itoa(len(payload))+" peer="+w.PeerAddr)
	}
	return err
}
