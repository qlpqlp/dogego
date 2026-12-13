// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"fmt"
	"net"
	"time"

	"dogego/applog"
	"dogego/extensions"
)

// extNegotiateReadWait bounds the single reply read. Core peers never answer
// exthello; waiting on the leftover handshake deadline (20s) held attachSession
// and the dial batch behind one quiet socket.
const extNegotiateReadWait = 2 * time.Second

// maybeNegotiateExtensions runs the overlay handshake on the link's own writer and
// frame reader. A Core peer's first message (getheaders, inv, ping...) read during
// negotiation is pushed back so the session loop still handles it.
func maybeNegotiateExtensions(conn net.Conn, magic [4]byte, peerAddr string, mgr *extensions.Manager, mw *MsgWriter) {
	if mgr == nil || conn == nil || peerAddr == "" || mw == nil {
		return
	}
	read := func() (string, []byte, error) {
		_ = conn.SetReadDeadline(time.Now().Add(extNegotiateReadWait))
		return mw.ReadMessage()
	}
	enabled, leftCmd, leftPl, err := mgr.NegotiateWith(mw.Write, read, peerAddr)
	if leftCmd != "" {
		mw.PushBackMessage(leftCmd, leftPl)
	}
	if err != nil {
		applog.Line("extensions", fmt.Sprintf("peer %s negotiation: %v", peerAddr, err))
		return
	}
	if len(enabled) > 0 {
		applog.Line("extensions", fmt.Sprintf("peer %s overlays: %v", peerAddr, enabled))
		mgr.NotifyPeerNegotiated(peerAddr, enabled, extensionSendFunc(mw, magic))
	}
}

func handleExtensionP2P(mgr *extensions.Manager, peerAddr, cmd string, payload []byte, send func(string, []byte) error) bool {
	if mgr == nil {
		return false
	}
	handled, err := mgr.HandleP2PMessage(peerAddr, cmd, payload, send)
	if err != nil {
		applog.Line("extensions", fmt.Sprintf("peer %s %s: %v", peerAddr, cmd, err))
	}
	return handled
}

// extensionSendFunc writes overlay frames through the link's serialized writer.
// Writing straight to the conn interleaved with concurrent P2P frames and
// corrupted the outbound stream for the peer.
func extensionSendFunc(mw *MsgWriter, magic [4]byte) func(string, []byte) error {
	if mw == nil {
		return nil
	}
	_ = magic
	return mw.Write
}
