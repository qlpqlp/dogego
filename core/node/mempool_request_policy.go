// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"dogego/chain"
	"dogego/wire"
)

// peerAcceptsMempoolRequest reports whether a BIP35 "mempool" request is safe on
// this peer. Core (net_processing.cpp, MEMPOOL): a node running without NODE_BLOOM
// (-peerbloomfilters=0, the default on many public Dogecoin nodes) answers an
// unsolicited mempool request from a non-whitelisted peer by disconnecting it:
// "mempool request with bloom filters disabled, disconnect peer". DogeGo asked every
// outbound relay for its mempool right after the handshake, so those peers dropped us
// about 1ms after our first getheaders and were redialed every maintainer tick
// (live: one address with 1,160 attempts, another with 668). The redial storm burned
// the outbound budget on peers that could never announce a block to us.
//
// Peers whose version message does not carry NODE_BLOOM are left alone; the tx
// relay still fills from inv/tx on those links. Unknown services (nil version) are
// treated as not accepting, since the handshake always decodes services.
func peerAcceptsMempoolRequest(dv *wire.DecodedVersion) bool {
	if dv == nil {
		return false
	}
	return dv.Services&chain.ServiceBloom != 0
}
