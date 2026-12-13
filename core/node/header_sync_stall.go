// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/store"
)

const (
	// headerSyncStallEarlyIBD is how long one link may stay silent after getheaders
	// while a peer still advertises headers we lack before another peer is tried.
	// A healthy peer answers a 2000-header window in well under a second.
	headerSyncStallEarlyIBD    = 15 * time.Second
	headerSyncStallDefault     = 90 * time.Second
	headerAdvanceWatchInterval = 40 * time.Second
	// headerQuietPeerLeadWait is how long a 0 or 1 block advertised lead may sit
	// before the watchdog closes the dedicated header session. Dogecoin blocks
	// are ~1 minute; rotating every 40s on a handshake snapshot stuck the tip.
	headerQuietPeerLeadWait = 3 * time.Minute
	headerTopUpDuringIBD    = 15 * time.Second // was 45s; mesh peers still push via sendheaders
	// headerTopUpNearTip is the backup getheaders poll once the tip is fresh.
	// Inv and sendheaders are the millisecond path; this only covers a missed announcement.
	headerTopUpNearTip          = 250 * time.Millisecond
	headerSyncBackgroundInitial = 5 * time.Second
	// headerGetHeadersBusyWait is the per-read timeout while waiting for a headers
	// reply. MemeBlocks retries getheaders on the same peer after 5s of silence.
	headerGetHeadersBusyWait = 5 * time.Second
	// headerTipFollowReadIdle caps ReadMessage on a quiet link so the next getheaders
	// or body getdata is not stuck behind a multi-second sleep. An inbound inv still
	// wakes the read immediately.
	headerTipFollowReadIdle = 200 * time.Millisecond
	// headerIBDShortStallThrough keeps short peer-rotate timeouts until mainnet assumevalid
	// height. Past 1M, header nTime is still ancient; Core's 24h formula would allow ~2h hangs.
	headerIBDShortStallThrough = 6_205_500
)

// Core net_processing.h HEADERS_DOWNLOAD_TIMEOUT_* (microseconds).
const (
	headersDownloadTimeoutBaseUs      = 15 * 60 * 1_000_000
	headersDownloadTimeoutPerHeaderUs = 1000
)

// headersSyncTimeoutFromCore matches Core's initial-headers-sync stall window when the
// header tip block time is more than 24h behind adjusted network time.
func headersSyncTimeoutFromCore(headerTipBlockTime, nowUnix, blockIntervalSec int64) time.Duration {
	if headerTipBlockTime <= 0 || nowUnix <= 0 {
		return headerSyncStallDefault
	}
	if nowUnix-headerTipBlockTime < 24*60*60 {
		return headerSyncStallDefault
	}
	if blockIntervalSec <= 0 {
		blockIntervalSec = 60
	}
	age := nowUnix - headerTipBlockTime
	us := headersDownloadTimeoutBaseUs + headersDownloadTimeoutPerHeaderUs*age/blockIntervalSec
	d := time.Duration(us) * time.Microsecond
	if d < headerSyncStallDefault {
		return headerSyncStallDefault
	}
	if d > 2*time.Hour {
		return 2 * time.Hour
	}
	return d
}

// shouldRetryGetHeadersAfterTimeout resends getheaders on the same TCP link
// instead of treating a short read timeout as a fatal peer failure.
func shouldRetryGetHeadersAfterTimeout(lastHeaders, waitStart time.Time, stallLimit time.Duration, now time.Time) bool {
	idleSince := waitStart
	if !lastHeaders.IsZero() {
		idleSince = lastHeaders
	}
	if idleSince.IsZero() {
		return true
	}
	if stallLimit <= 0 {
		stallLimit = headerSyncStallEarlyIBD
	}
	return now.Sub(idleSince) < stallLimit
}

// headerWaitStalledBeforeFirstReply is true when getheaders was sent but no headers
// message arrived within stallLimit. Inv/ping must not disable this: lastHeadersReceived
// stays zero, so the post-headers stall check never runs (live: dedicated hung on inv).
func headerWaitStalledBeforeFirstReply(waitStart, lastHeaders time.Time, stallLimit time.Duration, now time.Time) bool {
	if !lastHeaders.IsZero() {
		return false
	}
	if waitStart.IsZero() {
		return false
	}
	if stallLimit <= 0 {
		stallLimit = headerSyncStallEarlyIBD
	}
	return now.Sub(waitStart) > stallLimit
}

// shouldSendGetHeadersFromInvDuringWait is false while a getheaders round is still
// inside the busy-wait window. Extra writes on inv piled up on the dedicated link
// and the peer answered inv instead of the in-flight getheaders.
func shouldSendGetHeadersFromInvDuringWait(lastGetHeaders time.Time, now time.Time) bool {
	if lastGetHeaders.IsZero() {
		return true
	}
	return now.Sub(lastGetHeaders) >= headerGetHeadersBusyWait
}

func headerTipBlockTimeUnix(j *store.HeaderJournal, tip int64) int64 {
	if j == nil || tip < 0 {
		return 0
	}
	h80, err := j.ReadHeaderAt(tip)
	if err != nil || len(h80) < 72 {
		return 0
	}
	return int64(binary.LittleEndian.Uint32(h80[68:72]))
}

// headerSyncStallLimit is how long we wait on one TCP link without a headers message before rotating peers.
func headerSyncStallLimit(localTip int64, peerStart int32, bodiesBehind bool, headerTipTime, nowUnix int64) time.Duration {
	_ = bodiesBehind
	farBehindPeer := peerStart > 0 && int64(peerStart) > localTip
	if farBehindPeer || outstandingUnknownAnnounced() {
		return headerSyncStallEarlyIBD
	}
	// Until assumevalid height (or tip time is actually recent), header nTime is years old.
	// Core's 24h+ stall formula would allow up to 2h on a dead link and freeze IBD past 1M.
	if localTip < headerIBDShortStallThrough {
		return headerSyncStallDefault
	}
	// Use Core's longer stall window when the header tip nTime is still
	// "not too ancient". Unit tests expect the 48h boundary to qualify.
	if headerTipTime > 0 && nowUnix > 0 && nowUnix-headerTipTime <= 48*60*60 {
		if core := headersSyncTimeoutFromCore(headerTipTime, nowUnix, 60); core > headerSyncStallDefault {
			return core
		}
	}
	return headerSyncStallDefault
}

func isHeaderSyncYieldForBackground(err error) bool {
	return err != nil && strings.Contains(err.Error(), "background catch-up required")
}

// shouldContinueHeaderCatchUpDuringIBD reports whether the header tip is still far behind the network
// (needs aggressive / dedicated header catch-up). Tip-follow for a small lead uses headersBehindPeerTip.
func shouldContinueHeaderCatchUpDuringIBD(j *store.HeaderJournal, peerStart int32) bool {
	if j == nil {
		return false
	}
	if outstandingUnknownAnnounced() {
		return true
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 1 {
		return false
	}
	// version.nStartingHeight is a handshake snapshot. It does not move when the
	// network mines the next blocks. Core/btcd/ltcd keep asking getheaders (and
	// follow inv/headers announcements) until the header nTime is fresh.
	// Gating that on tip < assumevalid froze catch-up once mainnet passed 5.05M:
	// peers still advertised the local height, dedicated headers stopped, and the
	// tip sat minutes behind (live: height 6395445, nTime 285s old, 1.6 headers/min).
	return continueHeaderCatchUp(tip, peerStart, HeaderTipStaleNow(j))
}

// continueHeaderCatchUp is the catch-up decision after the journal tip is known.
// A stale header nTime always continues, including when every peer's handshake
// height equals the local tip. A fresh nTime continues only when some peer is ahead.
func continueHeaderCatchUp(localTip int64, peerStart int32, stale bool) bool {
	if stale || outstandingUnknownAnnounced() {
		return true
	}
	if peerStart > 0 {
		return int64(peerStart) > localTip
	}
	return false
}

// headersBehindPeerTip is true when any connected peer's best known height is strictly ahead
// of the local header tip. Core keeps getheaders/announcement follow active for any lead
// (not only tip+32); the +32 lead is for deep IBD pause / dedicated-header decisions only.
func headersBehindPeerTip(j *store.HeaderJournal, peerStart int32) bool {
	if j == nil || peerStart <= 0 {
		return false
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return true
	}
	return int64(peerStart) > tip
}

// headerPeerLead is how many heights the best advertised peer is ahead of the
// local header tip. Handshake nStartingHeight and inv tip+1 are snapshots.
func headerPeerLead(j *store.HeaderJournal, peerStart int32) int64 {
	if j == nil || peerStart <= 0 {
		return 0
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return 1
	}
	lead := int64(peerStart) - tip
	if lead < 0 {
		return 0
	}
	return lead
}

// watchdogLeaveDedicatedTipFollow is true when dedicated getheaders is live and
// recently got an empty headers reply at the mining tip. A 1-height advertised
// lead is a handshake/inv snapshot, not a hung session (live: empty polls at
// 6385020 then watchdog closed dedicated because a peer version said 6385021).
// watchdogWaitForNextBlock is true while the mesh is at most one block ahead and
// the local tip has not been still long enough to call the session hung.
func watchdogWaitForNextBlock(peerLead int64, sinceAdvance time.Duration) bool {
	return peerLead <= 1 && sinceAdvance >= 0 && sinceAdvance < headerQuietPeerLeadWait
}

// watchdogHoldQuietLead is true only while a 0/1-height handshake lead can sit
// without rotating. A stale header nTime means the mesh is already ahead; waiting
// the full quiet window left the tip 2+ minutes old on outbound-only hosts.
func watchdogHoldQuietLead(j *store.HeaderJournal, peerLead int64, sinceAdvance time.Duration) bool {
	if HeaderTipStaleNow(j) {
		return false
	}
	return watchdogWaitForNextBlock(peerLead, sinceAdvance)
}

func watchdogLeaveDedicatedTipFollow(dedicatedOn bool, peerLead int64, recentEmptyPoll bool) bool {
	if !dedicatedOn || !recentEmptyPoll {
		return false
	}
	return peerLead <= 1
}

// peerEmptyHeadersCaughtUp is true when an empty getheaders reply means this peer has
// nothing past our locator. Any advertised lead (including the live 26-block gap inside
// the old tip+32 latch) must keep catch-up running.
func peerEmptyHeadersCaughtUp(localTip int64, peerStart int32) bool {
	if peerStart <= 0 {
		return true
	}
	if localTip < 0 {
		return false
	}
	// Handshake/inv snapshots are often tip+1 of a block that is still being mined.
	// Treat a one-height lead the same as Core: this peer has nothing past our locator.
	return int64(peerStart) <= localTip+1
}

// LivePeerReadIdle is the ReadMessage timeout on a quiet link so tip-follow getheaders
// can run. Body IBD uses a short pump timeout; otherwise do not sleep 90s between polls.
func LivePeerReadIdle(bodiesDownloadActive bool) time.Duration {
	// Body download used to sleep 4s between polls, so a new header sat until the
	// next wake before getdata. The same short idle covers headers and bodies.
	_ = bodiesDownloadActive
	return headerTipFollowReadIdle
}

// shouldForceHeaderRecoveryRestart is true only after recovery has been stuck for the
// watchdog interval. A zero lastForce (first suppress) must not cancel live dials.
func shouldForceHeaderRecoveryRestart(suppressed int, lastForce time.Time, now time.Time) bool {
	if suppressed < 2 {
		return false
	}
	if lastForce.IsZero() {
		return false
	}
	return now.Sub(lastForce) >= 2*time.Minute
}

// shouldForceRestartWedgedHeaderRecovery is true when a force kick (watchdog or
// sleep-resume) finds recovery already running and the journal tip has not
// advanced recently. Waiting for suppressed>=2 and 2 minutes left a dead
// recovery goroutine holding the flag after hibernate.
func shouldForceRestartWedgedHeaderRecovery(force, alreadyRunning, recentProgress bool) bool {
	return alreadyRunning && force && !recentProgress
}

// StartHeaderAdvanceWatchdog kicks background header sync when the journal tip stops advancing during IBD.
func StartHeaderAdvanceWatchdog(ctx context.Context, net chain.Network, j *store.HeaderJournal, peerStartHeight func() int32, shouldCatchUp func(*store.HeaderJournal, int32) bool, kick func()) {
	if j == nil || kick == nil {
		return
	}
	if shouldCatchUp == nil {
		shouldCatchUp = func(j *store.HeaderJournal, peerH int32) bool {
			return shouldContinueHeaderCatchUpDuringIBD(j, peerH)
		}
	}
	go func() {
		ticker := time.NewTicker(headerAdvanceWatchInterval)
		defer ticker.Stop()
		var lastTip int64 = -1
		var lastAdvance time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				j.ReconcileCountCacheFromDisk()
				tip, err := j.TipHeight()
				if err != nil {
					continue
				}
				peerH := int32(0)
				if peerStartHeight != nil {
					peerH = peerStartHeight()
				}
				if !shouldCatchUp(j, peerH) {
					lastTip = tip
					lastAdvance = time.Now()
					continue
				}
				// Empty getheaders at the advertised tip is waiting for the next ~1/min
				// block. Header nTime >2min and a 1-block handshake/inv lead must not
				// look like a hung dedicated session.
				lead := headerPeerLead(j, peerH)
				// An empty poll from the dedicated peer is not progress once the
				// tip block is older than a couple of minutes. Resetting
				// lastAdvance here left getheaders on one silent socket while
				// every other peer was inside a body read (live: tip 6386413,
				// peers at 6386542, for minutes).
				if !HeaderTipStaleNow(j) && watchdogLeaveDedicatedTipFollow(dedicatedHeaderRunning(), lead, recentDedicatedEmptyHeadersPoll(headerAdvanceWatchInterval)) {
					lastTip = tip
					lastAdvance = time.Now()
					continue
				}
				if !lastAdvance.IsZero() && watchdogHoldQuietLead(j, lead, time.Since(lastAdvance)) {
					continue
				}
				if tip != lastTip {
					lastTip = tip
					lastAdvance = time.Now()
					continue
				}
				if lastAdvance.IsZero() {
					lastAdvance = time.Now()
					continue
				}
				stallWait := headerAdvanceWatchInterval
				// Deep catch-up: rotate faster than near-tip (40s left multi-minute plateaus).
				if peerH > 0 && tip >= 0 && int64(peerH) > tip+2048 {
					stallWait = 15 * time.Second
				}
				if time.Since(lastAdvance) < stallWait {
					continue
				}
				// Tip frozen past the watch interval with a large peer lead: rotate every
				// header fetcher. Do not trust RecentHeaderSyncProgress here - recovery can
				// refresh that clock while the journal tip is stuck (live: tip 2759337 for
				// minutes while recovery claimed "progress" at 2681337 for 1h+).
				if dedicatedHeaderRunning() {
					applog.Line("headers", fmt.Sprintf("header advance watchdog: dedicated header session stuck at tip %d; closing it so getheaders can rotate", tip))
					InterruptDedicatedHeaderSync()
				}
				wasRecovery := headerRecoveryRunning()
				if wasRecovery {
					applog.Line("headers", fmt.Sprintf("header advance watchdog: background recovery stuck at tip %d; forcing peer reprobe", tip))
					// Cancel + re-arm when the old goroutine exits. Also kick() immediately
					// below so relay getheaders do not wait up to 30s for that exit
					// (live: tip frozen after "forcing peer reprobe" with zero getheaders).
					RestartHeaderSyncBackgroundRecoverySoon(func() bool {
						kick()
						return headerRecoveryRunning()
					})
				}
				kick()
				if logNow, _ := RecordWatchdogHeaderStall(tip, peerH); logNow {
					applog.Line("headers", fmt.Sprintf("header advance watchdog: tip stuck at %d (peer height %d) - starting background header sync", tip, peerH))
					maybeNotePostAuxEraHeaderStall(net, tip)
				}
				lastAdvance = time.Now()
			}
		}
	}()
}
