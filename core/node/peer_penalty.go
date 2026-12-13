// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"strings"
	"sync/atomic"

	"dogego/applog"
	"dogego/rpc"
)

// Ban durations for block/header download failures (persisted via BanManager / banlist.json).
const (
	banBlockDownloadSec int64 = 24 * 60 * 60      // undersized stubs only (stall/timeout must not 24h-ban)
	banWrongMagicSec    int64 = 7 * 24 * 60 * 60 // wrong handshake / bad magic
)

// PeerDownloadBanHooks wires BanManager + PeerMgr for immediate ban+disconnect on download failures.
type PeerDownloadBanHooks struct {
	Ban rpc.BanManager
	PM  *PeerMgr
}

var peerDownloadBanHooks atomic.Pointer[PeerDownloadBanHooks]

// SetPeerDownloadBanHooks enables durable bans and disconnects for block/header fetch failures.
func SetPeerDownloadBanHooks(ban rpc.BanManager, pm *PeerMgr) {
	if ban == nil && pm == nil {
		peerDownloadBanHooks.Store(nil)
		return
	}
	peerDownloadBanHooks.Store(&PeerDownloadBanHooks{Ban: ban, PM: pm})
}

// peerAddrBanned reports whether addr's IP is under an active BanManager ban.
func peerAddrBanned(addr string) bool {
	h := peerDownloadBanHooks.Load()
	if h == nil || h.Ban == nil || addr == "" {
		return false
	}
	ip := peerHostIP(addr)
	return ip != nil && h.Ban.IsBanned(ip)
}

// banAndDropDownloadPeer persists a ban, disconnects the peer (including primary), and logs.
func banAndDropDownloadPeer(addr, reason string, banSec int64) {
	if addr == "" || banSec <= 0 {
		return
	}
	h := peerDownloadBanHooks.Load()
	if h == nil {
		return
	}
	ip := peerHostIP(addr)
	if ip == nil {
		return
	}
	key := strings.ToLower(ip.String())
	if h.Ban != nil {
		autoReason := "auto banned: " + reason
		if err := h.Ban.SetBanWithReason(key, "add", banSec, false, autoReason); err != nil {
			// Already banned is fine; still disconnect so we stop using the session.
			if !strings.Contains(err.Error(), "already banned") {
				applog.Line("net", "download ban failed "+key+": "+err.Error())
			}
		} else {
			days := banSec / 86400
			if days >= 1 && banSec%86400 == 0 {
				applog.Line("net", fmt.Sprintf("download ban %s for %dd (%s)", key, days, reason))
			} else {
				applog.Line("net", fmt.Sprintf("download ban %s for %ds (%s)", key, banSec, reason))
			}
		}
	}
	if h.PM != nil {
		_ = h.PM.DisconnectPeerForBan(addr)
	}
}

func dropDownloadPeer(addr string) {
	if addr == "" {
		return
	}
	h := peerDownloadBanHooks.Load()
	if h == nil || h.PM == nil {
		return
	}
	_ = h.PM.DisconnectPeerForBan(addr)
}

// penalizeBlockPeer records a block/header fetch failure on the block peer scorer and addrbook.
// Hard failures rotate the TCP session so another peer can serve the same heights.
// They must not 24h-ban: a timeout on a slow/firewalled host is not misbehavior, and
// banning the few peers that answered is what collapsed the mesh to 0 connected.
func penalizeBlockPeer(scorer *BlockPeerScorer, book *AddrBook, addr string, hard bool) {
	if addr == "" {
		return
	}
	if scorer != nil {
		scorer.NoteSessionFailure(addr, hard)
	}
	if book != nil && hard {
		book.NoteFailure(addr)
	}
	if hard {
		dropDownloadPeer(addr)
	}
}

// penalizeWrongNetworkPeer handles P2P framing with unexpected magic.
// Mid-session "bad magic" after a completed handshake is almost always a torn TCP
// stream (EOF/reset then garbage on the next read), not a foreign network. A 7-day
// BanManager ban here banned live DNS seed IPs and collapsed outbound to 0.
// Rotate the peer with a hard session penalty; durable bans stay for operator setban.
func penalizeWrongNetworkPeer(scorer *BlockPeerScorer, book *AddrBook, addr string, err error) {
	if addr == "" || err == nil || !strings.Contains(err.Error(), "bad magic") {
		penalizeBlockPeer(scorer, book, addr, true)
		return
	}
	penalizeBlockPeer(scorer, book, addr, true)
}

// penalizeStubBlockPeer bans a peer that returns undersized block stubs (24h).
func penalizeStubBlockPeer(scorer *BlockPeerScorer, book *AddrBook, addr string) {
	if addr == "" {
		return
	}
	if scorer != nil {
		scorer.NoteStubBlock(addr)
	}
	if book != nil {
		book.NoteFailure(addr)
	}
	banAndDropDownloadPeer(addr, "undersized block stub", banBlockDownloadSec)
}

// addrBookFromPeerMgr returns the learned address book when multi-peer P2P is active.
func addrBookFromPeerMgr(pm *PeerMgr) *AddrBook {
	if pm == nil {
		return nil
	}
	pm.mu.Lock()
	book := pm.addrs
	pm.mu.Unlock()
	return book
}

// activeAddrBook returns the peer manager book when wired, else the startup bootstrap book.
func activeAddrBook(pm *PeerMgr, bootstrap *AddrBook) *AddrBook {
	if book := addrBookFromPeerMgr(pm); book != nil {
		return book
	}
	return bootstrap
}
