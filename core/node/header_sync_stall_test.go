// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"strings"
	"testing"
	"time"
)

func TestHeaderSyncStallLimit_earlyIBD(t *testing.T) {
	clearUnknownAnnouncedHash()
	d := headerSyncStallLimit(4000, 6_221_339, true, 0, 0)
	if d != headerSyncStallEarlyIBD {
		t.Fatalf("want %v got %v", headerSyncStallEarlyIBD, d)
	}
}

func TestHeaderSyncStallLimit_earlyIBDAncientTipTimeNotMultiHour(t *testing.T) {
	clearUnknownAnnouncedHash()
	now := int64(1_700_000_000)
	tipTime := now - 400*24*3600 // header tip years behind wall clock during early IBD
	// Peer not far ahead of local tip: must not apply Core's multi-hour historical-headers timeout.
	d := headerSyncStallLimit(4000, 4000, false, tipTime, now)
	if d != headerSyncStallDefault {
		t.Fatalf("early IBD must not use Core multi-hour stall window, got %v want %v", d, headerSyncStallDefault)
	}
}

func TestHeaderSyncStallLimit_past1MStillShortUntilAssumeValid(t *testing.T) {
	clearUnknownAnnouncedHash()
	now := int64(1_700_000_000)
	tipTime := now - 400*24*3600
	d := headerSyncStallLimit(1_055_840, 6_300_000, false, tipTime, now)
	if d != headerSyncStallEarlyIBD {
		t.Fatalf("past 1M but before assumevalid with peer far ahead: want %v got %v", headerSyncStallEarlyIBD, d)
	}
	d2 := headerSyncStallLimit(1_055_840, 1_055_840, false, tipTime, now)
	if d2 != headerSyncStallDefault {
		t.Fatalf("past 1M ancient tip without far peer: want %v got %v", headerSyncStallDefault, d2)
	}
}

func TestHeaderSyncStallLimit_recentTipMayUseCoreWindow(t *testing.T) {
	clearUnknownAnnouncedHash()
	now := int64(1_700_000_000)
	tipTime := now - 48*3600
	d := headerSyncStallLimit(6_300_000, 6_300_000, false, tipTime, now)
	if d < 15*time.Minute {
		t.Fatalf("recent tip past assumevalid may use Core window, got %v", d)
	}
}

func TestHeaderSyncStallLimit_peerAheadPastAssumeValidIsShort(t *testing.T) {
	clearUnknownAnnouncedHash()
	now := int64(1_700_000_000)
	tipTime := now - 2*3600
	d := headerSyncStallLimit(6_383_645, 6_383_854, false, tipTime, now)
	if d != headerSyncStallEarlyIBD {
		t.Fatalf("peer ahead of a caught-up body tip must rotate in %v, got %v", headerSyncStallEarlyIBD, d)
	}
}

func TestRecoverableHeaderPeerErr_stall(t *testing.T) {
	err := errString("header sync stall: no headers for 30s at tip 4000 (peer height 6221339)")
	if !recoverableHeaderPeerErr(err) {
		t.Fatal("want recoverable stall")
	}
}

func TestRecoverableHeaderPeerErr_yieldBackground(t *testing.T) {
	err := errString("header sync yielded at height 4000 (peer 6221339): background catch-up required")
	if !recoverableHeaderPeerErr(err) {
		t.Fatal("want recoverable yield")
	}
	if !isHeaderSyncYieldForBackground(err) {
		t.Fatal("want yield detector")
	}
	if !shouldAutoRecoverHeaderSync(err) {
		t.Fatal("want auto-recover")
	}
	if !strings.Contains(err.Error(), "background catch-up required") {
		t.Fatal("message")
	}
}

func TestShouldRetryGetHeadersAfterTimeout(t *testing.T) {
	now := time.Now()
	wait := now.Add(-2 * time.Second)
	if !shouldRetryGetHeadersAfterTimeout(time.Time{}, wait, headerSyncStallEarlyIBD, now) {
		t.Fatal("first 5s timeout should retry on same peer")
	}
	stale := now.Add(-headerSyncStallEarlyIBD - time.Second)
	if shouldRetryGetHeadersAfterTimeout(time.Time{}, stale, headerSyncStallEarlyIBD, now) {
		t.Fatal("past stall window should rotate peer")
	}
	last := now.Add(-time.Second)
	if !shouldRetryGetHeadersAfterTimeout(last, wait, headerSyncStallEarlyIBD, now) {
		t.Fatal("recent headers should keep retrying")
	}
}

func TestHeaderWaitStalledBeforeFirstReply(t *testing.T) {
	now := time.Now()
	start := now.Add(-30 * time.Second)
	if !headerWaitStalledBeforeFirstReply(start, time.Time{}, headerSyncStallEarlyIBD, now) {
		t.Fatal("no headers message within stall window must rotate")
	}
	if headerWaitStalledBeforeFirstReply(now.Add(-time.Second), time.Time{}, headerSyncStallEarlyIBD, now) {
		t.Fatal("1s wait is not a stall")
	}
	if headerWaitStalledBeforeFirstReply(start, now, headerSyncStallEarlyIBD, now) {
		t.Fatal("after a headers reply the first-reply stall does not apply")
	}
}

func TestShouldSendGetHeadersFromInvDuringWait(t *testing.T) {
	now := time.Now()
	if !shouldSendGetHeadersFromInvDuringWait(time.Time{}, now) {
		t.Fatal("no in-flight getheaders")
	}
	if shouldSendGetHeadersFromInvDuringWait(now.Add(-time.Second), now) {
		t.Fatal("must not pile another getheaders on inv inside the busy-wait window")
	}
	if !shouldSendGetHeadersFromInvDuringWait(now.Add(-headerGetHeadersBusyWait-time.Millisecond), now) {
		t.Fatal("after busy-wait, inv may resend getheaders with hashStop")
	}
}

func TestHeaderSyncStallLimit_anyPeerLeadIsShort(t *testing.T) {
	clearUnknownAnnouncedHash()
	d := headerSyncStallLimit(6_384_936, 6_384_959, false, 0, 0)
	if d != headerSyncStallEarlyIBD {
		t.Fatalf("23-header lead must rotate in %v, got %v", headerSyncStallEarlyIBD, d)
	}
}

func TestHeaderSyncStallLimit_unknownInvIsShort(t *testing.T) {
	clearUnknownAnnouncedHash()
	d := headerSyncStallLimit(6_384_967, 6_384_962, false, 0, 0)
	if d != headerSyncStallDefault {
		t.Fatalf("handshake behind local tip with no inv: want %v got %v", headerSyncStallDefault, d)
	}
	noteUnknownAnnouncedHash([32]byte{0x11})
	defer clearUnknownAnnouncedHash()
	d = headerSyncStallLimit(6_384_967, 6_384_962, false, 0, 0)
	if d != headerSyncStallEarlyIBD {
		t.Fatalf("outstanding inv hash must rotate in %v, got %v", headerSyncStallEarlyIBD, d)
	}
}

func TestWatchdogLeaveDedicatedTipFollow(t *testing.T) {
	if !watchdogLeaveDedicatedTipFollow(true, 0, true) {
		t.Fatal("dedicated empty-polling at advertised tip must not be force-closed")
	}
	if !watchdogLeaveDedicatedTipFollow(true, 1, true) {
		t.Fatal("handshake/inv +1 with recent empty polls is a snapshot, not a stall")
	}
	if watchdogLeaveDedicatedTipFollow(true, 26, true) {
		t.Fatal("empty polls far behind the network must still rotate dedicated")
	}
	if watchdogLeaveDedicatedTipFollow(true, 1, false) {
		t.Fatal("silent dedicated (no empty replies) may rotate")
	}
	if watchdogLeaveDedicatedTipFollow(false, 0, true) {
		t.Fatal("no dedicated session: watchdog may still kick recovery")
	}
}

func TestWatchdogWaitForNextBlock(t *testing.T) {
	if !watchdogHoldQuietLead(nil, 1, 40*time.Second) {
		t.Fatal("fresh nTime (or nil journal) with a one-block lead waits for the next block")
	}
	if watchdogHoldQuietLead(nil, 1, 3*time.Minute) {
		t.Fatal("a one-block lead that sits for 3 minutes may rotate")
	}
	if watchdogWaitForNextBlock(1, 3*time.Minute) {
		t.Fatal("a one-block lead that sits for 3 minutes may rotate")
	}
	if watchdogWaitForNextBlock(12, time.Second) {
		t.Fatal("a real peer lead must still wake header recovery")
	}
}

func TestRecentDedicatedEmptyHeadersPoll(t *testing.T) {
	resetDedicatedEmptyHeadersPoll()
	if recentDedicatedEmptyHeadersPoll(headerAdvanceWatchInterval) {
		t.Fatal("no poll yet")
	}
	noteDedicatedEmptyHeadersPoll()
	if !recentDedicatedEmptyHeadersPoll(headerAdvanceWatchInterval) {
		t.Fatal("fresh empty poll is liveness")
	}
	lastDedicatedEmptyPollUnixNano.Store(time.Now().Add(-headerAdvanceWatchInterval - time.Second).UnixNano())
	if recentDedicatedEmptyHeadersPoll(headerAdvanceWatchInterval) {
		t.Fatal("stale empty poll is not liveness")
	}
	resetDedicatedEmptyHeadersPoll()
}

func TestHeaderPeerLead(t *testing.T) {
	if headerPeerLead(nil, 6385021) != 0 {
		t.Fatal("nil journal")
	}
}
