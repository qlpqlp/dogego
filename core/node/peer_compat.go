// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"strings"

	"dogego/chain"
	"dogego/wire"
)

// syncPeerHeightSlack is how far behind a peer may be and still stay connected.
// At tip, almost every inbound/outbound peer reports start_height a few blocks
// behind; treating "want == tip" as a hard floor emptied the mesh.
const syncPeerHeightSlack int64 = 200

// unusableSyncPeer explains why a completed version handshake is not a Dogecoin sync peer.
// DNS/addr gossip can include other networks that still speak a similar magic.
// wantHeight < 0 skips the height check (inbound peers, or header-only selection).
func unusableSyncPeer(dv *wire.DecodedVersion, p chain.Params, wantHeight int64) string {
	if dv == nil {
		return "missing version"
	}
	ua := strings.ToLower(dv.UserAgent)
	if alt := altcoinUserAgent(ua); alt != "" {
		return "incompatible user agent " + strings.TrimSpace(dv.UserAgent)
	}
	if wantHeight >= 0 && dv.StartHeight > 0 && int64(dv.StartHeight)+syncPeerHeightSlack < wantHeight {
		return fmt.Sprintf("peer height %d cannot serve block %d", dv.StartHeight, wantHeight)
	}
	_ = p
	return ""
}

func altcoinUserAgent(ua string) string {
	if ua == "" {
		return ""
	}
	if strings.Contains(ua, "doge") || strings.Contains(ua, "shibetoshi") {
		return ""
	}
	needles := []string{"bells", "litecoin", "/ltc", "luckycoin", "dogecash", "/bitcoin", "/btc:", "bitcoind"}
	for _, n := range needles {
		if strings.Contains(ua, n) {
			return n
		}
	}
	return ""
}
