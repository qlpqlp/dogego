// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"io/fs"
	"strings"
	"syscall"
)

// IsLocalStorageErr is a failure writing or reading our own datadir (disk full,
// permission, I/O). The peer's data was never judged, so it must not raise
// misbehavior (live: a full volume banned every honest header peer).
func IsLocalStorageErr(err error) bool {
	if err == nil {
		return false
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return true
	}
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "not enough space on the disk") ||
		strings.Contains(s, "no space left on device") ||
		strings.Contains(s, "disk quota exceeded") ||
		strings.Contains(s, "access is denied") ||
		strings.Contains(s, "the process cannot access the file")
}

// shouldTryNextHeaderSyncPeer reports whether header sync should continue with another peer or getheaders round.
func shouldTryNextHeaderSyncPeer(err error) bool {
	if err == nil {
		return false
	}
	if IsHeaderRewindRetryErr(err) {
		return true
	}
	return recoverableHeaderPeerErr(err)
}

// IsOrphanHeaderAnnouncement is a sendheaders/getheaders batch whose prev is not
// on our chain. Core does not ban the peer: it sends GETHEADERS(locator, announced.hash).
func IsOrphanHeaderAnnouncement(err error) bool {
	return err != nil && strings.Contains(err.Error(), "does not extend local tip or known ancestor")
}

// IsForkFromGenesisHeaderErr is a headers reply that starts at genesis while we already
// have a tip. btcd/ltcd disconnect that peer and pick another; Core answered from genesis
// because no locator hash was known. Not invalid headers - do not raise misbehavior.
func IsForkFromGenesisHeaderErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "fork from genesis while local tip height")
}

// InboundHeadersErrorPolicy classifies ApplyHeadersMessage failures for steady-state P2P handling.
// Local journal rewinds must not increment peer misbehavior; transport/peer-chain errors should try recovery.
func InboundHeadersErrorPolicy(err error) (retryTopUp bool, pausePrimary bool, misbehavior bool) {
	if err == nil {
		return false, false, false
	}
	if IsHeaderRewindRetryErr(err) {
		return true, false, false
	}
	if IsLocalStorageErr(err) {
		return false, false, false
	}
	if strings.Contains(err.Error(), "fork deferred (marginal chain work") {
		return false, false, false
	}
	if IsOrphanHeaderAnnouncement(err) {
		return false, false, false
	}
	if IsForkFromGenesisHeaderErr(err) {
		// Peer does not share our tip - pause this link's header push; try others.
		return false, true, false
	}
	if recoverableHeaderPeerErr(err) {
		return false, true, false
	}
	return false, false, true
}
