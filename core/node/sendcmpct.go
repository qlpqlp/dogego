// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"dogego/wire"
)

// NoteSendCmpctEphemeral decodes a peer sendcmpct on a short-lived header-sync or
// block-assist link. Nothing is sent back: our full-block preference already went
// out after verack, and answering each sendcmpct made two DogeGo nodes echo it forever.
func NoteSendCmpctEphemeral(payload []byte) (peerWantsCmpctAnnounce bool, err error) {
	peer, err := wire.DecodeSendCmpct(payload)
	if err != nil {
		return false, err
	}
	return peer.Announce, nil
}

// SendCmpctDeclineOnConnect announces full-block preference after verack (Core post-handshake).
func SendCmpctDeclineOnConnect(mw *MsgWriter) error {
	body, err := wire.DefaultSendCmpctDecline()
	if err != nil {
		return err
	}
	return mw.Write("sendcmpct", body)
}
