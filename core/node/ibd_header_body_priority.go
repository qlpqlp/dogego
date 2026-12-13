// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"strconv"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/store"
)

// reconcileHeaderCatchUpPending arms body download while headers are already far ahead of
// stored bodies. It does not clear headerCatchUpPending: unknown peer height must not
// look like "headers caught the network" (MemeBlocks keeps getheaders until pc.height <= tip).
func reconcileHeaderCatchUpPending(bs *BlockStoreCtx, pending *atomic.Bool, raw *progressiveRawState) {
	if bs == nil {
		return
	}
	if !BodiesBehindHeaders(bs) {
		return
	}
	if raw != nil {
		raw.ensureBodyDownloadArmed(bs)
	}
	_ = pending
}

// headerCatchUpResumeCooldown limits re-arming heavy header recovery. Tip-follow
// getheaders on live peers is independent and polls at headerTopUpNearTip.
const headerCatchUpResumeCooldown = headerTopUpDuringIBD

// MaybeResumeHeaderCatchUpAfterBodyIBD re-arms header sync when forward body IBD no longer pauses
// getheaders but local headers still trail the network (e.g. 534k partial sync → mainnet tip).
func MaybeResumeHeaderCatchUpAfterBodyIBD(
	j *store.HeaderJournal,
	bs *BlockStoreCtx,
	peerStart int32,
	wasBodyIBDPaused *bool,
	pending *atomic.Bool,
	lastKick *time.Time,
	kick func(force bool) bool,
) bool {
	if j == nil || bs == nil || wasBodyIBDPaused == nil || pending == nil || kick == nil {
		return false
	}
	paused := ShouldPauseHeaderCatchUpForBodyIBD(bs, peerStart)
	wasPaused := *wasBodyIBDPaused
	*wasBodyIBDPaused = paused
	if wasPaused != paused {
		cont := bs.ContiguousRawHeight()
		tip, _ := j.TipHeight()
		applog.Debug("ibd", "phase header_pause="+strconv.FormatBool(paused)+
			" connect_defer="+strconv.FormatBool(ShouldDeferConnectForBodyDownload(bs))+
			" tip="+strconv.FormatInt(tip, 10)+
			" cont="+strconv.FormatInt(cont, 10)+
			" peerStart="+strconv.FormatInt(int64(peerStart), 10))
	}
	if paused {
		return false
	}
	tip, _ := j.TipHeight()
	needHeaders := ShouldRequestHeadersNow(tip, peerStart) || shouldContinueHeaderCatchUpDuringIBD(j, peerStart)
	if !needHeaders {
		return false
	}
	unattended := HeaderFetchUnattended(pending.Load(), dedicatedHeaderRunning(), headerRecoveryRunning(), paused)
	if pending.Load() && !unattended {
		return false
	}
	transition := wasPaused && !paused
	if !transition && !unattended {
		if lastKick != nil && !lastKick.IsZero() && time.Since(*lastKick) < headerCatchUpResumeCooldown {
			return false
		}
	}
	if unattended && lastKick != nil && !lastKick.IsZero() && time.Since(*lastKick) < headerTopUpNearTip {
		return false
	}
	pending.Store(true)
	ok := kick(unattended)
	if ok {
		if lastKick != nil {
			*lastKick = time.Now()
		}
		if unattended {
			applog.Line("headers", "header catch-up pending with no active fetcher - starting getheaders immediately")
		} else if transition {
			applog.Line("headers", "body IBD pause lifted at header "+strconv.FormatInt(tip, 10)+
				" - resuming header catch-up toward network height "+strconv.FormatInt(int64(peerStart), 10))
		} else {
			applog.Line("headers", "local header tip "+strconv.FormatInt(tip, 10)+
				" behind network "+strconv.FormatInt(int64(peerStart), 10)+" - arming header catch-up")
		}
	}
	return ok
}
