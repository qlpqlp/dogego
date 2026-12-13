// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/consensus"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// maxAlreadyKnownHeaderRounds is how many already-stored 2000-header windows we
// accept on one TCP link before rotating. Core MAX_HEADERS_RESULTS is 2000, so a
// locator that first matches far behind our tip needs several getheaders rounds
// before the peer sends headers past the local tip. 8 rounds only cover ~16k of
// walk-up; live tip plateaus at ~387k needed more rounds before the next append.
const maxAlreadyKnownHeaderRounds = 64

var lastAlreadyKnownHeaderLogUnix atomic.Int64

// HeaderRequestContext binds a headers reply to the exact locator that was
// sent.  Header IBD may receive a reply after another goroutine advanced the
// journal; classifying that reply against the new tip turns normal duplicate
// work into a false locator miss.
type HeaderRequestContext struct {
	AnchorHeight  int64
	AnchorHash    [32]byte
	LocatorHeight map[[32]byte]int64
}

// ShouldRetryGetHeadersAfterKnownWindow is true when ApplyHeadersMessage returned
// count=0 because the peer resent headers already on disk (partialBatch=false).
// A wire-empty headers list (partialBatch=true) means this peer has nothing past
// the locator.
func ShouldRetryGetHeadersAfterKnownWindow(partialBatch bool) bool {
	return !partialBatch
}

func noteAlreadyKnownHeaderWindow(n int, tip int64) {
	if n <= 0 {
		return
	}
	now := time.Now().Unix()
	prev := lastAlreadyKnownHeaderLogUnix.Load()
	if now-prev < 10 || !lastAlreadyKnownHeaderLogUnix.CompareAndSwap(prev, now) {
		return
	}
	applog.Line("headers", fmt.Sprintf("peer resent %d already-stored header(s); requesting next window (tip %d)", n, tip))
}

func prepareHeadersForConnect(j *store.HeaderJournal, aux *store.HeaderAuxJournal, decoded []wire.DecodedHeader, bs *BlockStoreCtx) error {
	return prepareHeadersForConnectImpl(j, aux, decoded, bs)
}

// prepareHeadersForConnect truncates the journal when the first header builds on a fork ancestor
// (Core reorg), or returns an error if the batch does not connect to genesis or the active chain.
func prepareHeadersForConnectImpl(j *store.HeaderJournal, aux *store.HeaderAuxJournal, decoded []wire.DecodedHeader, bs *BlockStoreCtx) error {
	return prepareHeadersForConnectRequest(j, aux, decoded, bs, nil)
}

func prepareHeadersForConnectRequest(j *store.HeaderJournal, aux *store.HeaderAuxJournal, decoded []wire.DecodedHeader, bs *BlockStoreCtx, req *HeaderRequestContext) error {
	return prepareHeadersForConnectValidated(j, aux, decoded, bs, req, nil)
}

// prepareHeadersForConnectValidated is prepareHeadersForConnectRequest with an
// optional check of the incoming branch against its fork ancestor, run before
// the journal is truncated.
func prepareHeadersForConnectValidated(j *store.HeaderJournal, aux *store.HeaderAuxJournal, decoded []wire.DecodedHeader, bs *BlockStoreCtx, req *HeaderRequestContext, validateFork func(forkAt int64) error) error {
	if len(decoded) == 0 {
		return nil
	}
	var firstPrev [32]byte
	copy(firstPrev[:], decoded[0].Header80[4:36])
	tipHash, err := j.LastTipHash()
	if err != nil {
		return err
	}
	if firstPrev == tipHash {
		return nil
	}
	var z [32]byte
	if firstPrev == z {
		count, err := j.Count()
		if err != nil {
			return err
		}
		if count > 1 {
			// Peer LocateHeaders found no locator match (Core/btcd: reply from genesis).
			// Local tip is not on this peer's chain - rotate peers; do not ban (btcd disconnects).
			return fmt.Errorf("headers: fork from genesis while local tip height %d", count-1)
		}
		return nil
	}
	forkAt, err := j.HeightByBlockHashLE(firstPrev)
	if err != nil && req != nil {
		if h, ok := req.LocatorHeight[firstPrev]; ok {
			forkAt, err = h, nil
		}
	}
	if err != nil {
		return fmt.Errorf("headers: batch does not extend local tip or known ancestor: %w", err)
	}
	tipH, err := j.TipHeight()
	if err != nil {
		return err
	}
	if forkAt >= tipH {
		// firstPrev is not the tip, yet it resolved to the tip height: a cached id or
		// locator disagrees with the files. Truncating to the same height changed
		// nothing and repeated for hours (live: tip frozen at 6444293).
		j.DropReadCaches()
		return fmt.Errorf("headers: batch parent resolves to tip height %d but is not the tip; dropped header caches, retry getheaders", tipH)
	}
	var inc, cur *big.Int
	prefer := false
	if forkAt < tipH {
		var err1, err2 error
		inc, err1 = incomingChainWork(decoded)
		cur, err2 = journalChainWork(j, forkAt+1, tipH)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("headers: fork chain work unavailable (incoming %v, displaced %v)", err1, err2)
		}
		if bs != nil && bs.Policy != nil {
			if ph := bs.Policy.PreciousHash(); ph != "" && HeadersBatchContainsHash(decoded, ph) {
				prefer = true
			}
		}
		if err1 == nil && err2 == nil && inc.Cmp(cur) < 0 {
			// preciousblock prefers equal work. It does not switch to a lighter chain.
			return fmt.Errorf("headers: fork rejected (insufficient chain work)")
		}
		if err1 == nil && err2 == nil && inc.Cmp(cur) == 0 && !prefer {
			return fmt.Errorf("headers: fork rejected (insufficient chain work)")
		}
		if bs != nil && bs.forkProbe != nil {
			bs.forkProbe(forkAt, firstPrev)
		}
		if err1 == nil && err2 == nil && shouldDeferMarginalReorg(inc, cur, prefer) {
			applog.Line("headers", fmt.Sprintf("marginal fork at height %d: deferring reorg (incoming +%s chain work)", forkAt,
				new(big.Int).Sub(inc, cur).String()))
			return marginalReorgErr(inc, cur)
		}
		if err1 == nil && bs != nil && bs.chainElection != nil {
			elCtx, cancel := context.WithTimeout(context.Background(), forkElectionSyncTimeout+time.Second)
			errEl := bs.chainElection(elCtx, forkAt, firstPrev, decoded, inc)
			cancel()
			if errEl != nil {
				return errEl
			}
		}
		// Core switches only to a branch whose headers it already accepted.
		// Truncating first and validating after left the journal one block short
		// with the winning branch dropped (live: fork at 6448039, tip stuck while
		// peers were at 6448043).
		if validateFork != nil {
			if err := validateFork(forkAt); err != nil {
				return fmt.Errorf("headers: fork at %d rejected before reorg: %w", forkAt, err)
			}
		}
		if err1 == nil && err2 == nil {
			logReorgChainWork(forkAt, tipH, inc, cur, prefer)
		}
	}
	applog.Line("headers", fmt.Sprintf("reorg: truncating header journal from height %d to %d (new fork)", tipH, forkAt))
	if forkAt < tipH {
		recordHeaderReorgAnalytics(j, aux, bs, forkAt, tipH, decoded, inc, cur, prefer)
	}
	return truncateChainToHeightLocked(j, aux, bs, forkAt)
}

// skipHeadersAlreadyOnActiveChain drops a prefix that already sits on the journal.
// Parallel relays often resend the same 2000-header locator window; treating that as a
// reorg was truncating tip 2000→0 with "beats fork window by 0".
func skipHeadersAlreadyOnActiveChain(j *store.HeaderJournal, decoded []wire.DecodedHeader) ([]wire.DecodedHeader, error) {
	return skipHeadersAlreadyOnActiveChainRequest(j, decoded, nil)
}

func skipHeadersAlreadyOnActiveChainRequest(j *store.HeaderJournal, decoded []wire.DecodedHeader, req *HeaderRequestContext) ([]wire.DecodedHeader, error) {
	if j == nil || len(decoded) == 0 {
		return decoded, nil
	}
	var firstPrev [32]byte
	copy(firstPrev[:], decoded[0].Header80[4:36])
	tipHash, err := j.LastTipHash()
	if err != nil {
		return nil, err
	}
	if firstPrev == tipHash {
		return decoded, nil
	}
	firstHash := pow.BlockHashLE(decoded[0].Header80)
	forkAt, err := j.HeightByBlockHashLE(firstHash)
	if err == nil && forkAt >= 0 {
		forkAt--
	} else {
		forkAt, err = j.HeightByBlockHashLE(firstPrev)
		if err != nil && req != nil {
			if h, ok := req.LocatorHeight[firstPrev]; ok {
				forkAt, err = h, nil
			}
		}
		if err != nil {
			return decoded, nil
		}
	}
	tipH, err := j.TipHeight()
	if err != nil {
		return nil, err
	}
	n := 0
	for n < len(decoded) {
		h := forkAt + 1 + int64(n)
		if h > tipH {
			break
		}
		have, err := j.ReadHeaderAt(h)
		if err != nil {
			return nil, err
		}
		if len(decoded[n].Header80) != 80 || !bytes.Equal(have, decoded[n].Header80) {
			break
		}
		n++
	}
	if n == 0 {
		return decoded, nil
	}
	if n == len(decoded) {
		// Entire batch already on disk. If it connects far below the tip, the peer
		// answered from genesis (or a deep ancestor) because our tip hash is not on
		// their chain - Core LocateHeaders fallback. btcd disconnects that peer;
		// treating this as a benign "already-known" window froze dedicated sync
		// (live: tip-only locator → genesis window → rotate forever, tip stuck).
		const locatorMissBehind = int64(100_000)
		if tipH > locatorMissBehind && forkAt < tipH-locatorMissBehind {
			return nil, fmt.Errorf("headers: fork from genesis while local tip height %d", tipH)
		}
		return decoded[:0], nil
	}
	return decoded[n:], nil
}

// ApplyHeadersMessage decodes a P2P "headers" payload, validates against the journal and chain
// rules, and appends. Used during initial getheaders sync and for post-handshake header announcements
// (Core sends these after both sides enable sendheaders).
func ApplyHeadersMessage(j *store.HeaderJournal, aux *store.HeaderAuxJournal, p chain.Params, pl []byte, nowUnix int64, bs *BlockStoreCtx) (count int, partialBatch bool, err error) {
	return ApplyHeadersMessageWithRequest(j, aux, p, pl, nowUnix, bs, nil)
}

// ApplyHeadersMessageWithRequest applies a reply using the locator metadata
// captured when getheaders was sent.
func ApplyHeadersMessageWithRequest(j *store.HeaderJournal, aux *store.HeaderAuxJournal, p chain.Params, pl []byte, nowUnix int64, bs *BlockStoreCtx, req *HeaderRequestContext) (count int, partialBatch bool, err error) {
	err = withHeaderChainWriteErr(func() error {
		var innerErr error
		count, partialBatch, innerErr = applyHeadersMessageLockedRequest(j, aux, p, pl, nowUnix, bs, req)
		return innerErr
	})
	return count, partialBatch, err
}

func applyHeadersMessageLocked(j *store.HeaderJournal, aux *store.HeaderAuxJournal, p chain.Params, pl []byte, nowUnix int64, bs *BlockStoreCtx) (count int, partialBatch bool, err error) {
	return applyHeadersMessageLockedRequest(j, aux, p, pl, nowUnix, bs, nil)
}

func applyHeadersMessageLockedRequest(j *store.HeaderJournal, aux *store.HeaderAuxJournal, p chain.Params, pl []byte, nowUnix int64, bs *BlockStoreCtx, req *HeaderRequestContext) (count int, partialBatch bool, err error) {
	decoded, err := wire.DecodeHeadersPayload(pl)
	if err != nil {
		return 0, false, err
	}
	if len(decoded) == 0 {
		// Wire-empty headers list: this peer has nothing past the locator.
		return 0, true, nil
	}
	tipBefore, err := j.TipHeight()
	if err != nil {
		return 0, false, err
	}
	if rewound, err := maybeRewindStaleHeaderTimes(j, aux, p, decoded, bs); rewound {
		return 0, false, err
	} else if err != nil {
		return 0, false, err
	}
	beforeSkip := len(decoded)
	decoded, err = skipHeadersAlreadyOnActiveChainRequest(j, decoded, req)
	if err != nil {
		return 0, false, err
	}
	if len(decoded) == 0 {
		// Already-known locator window is not a tip-caught empty reply; callers must
		// keep getheaders while advertised peer height is still ahead.
		noteAlreadyKnownHeaderWindow(beforeSkip, tipBefore)
		return 0, false, nil
	}
	if bs != nil && bs.Policy != nil {
		for _, d := range decoded {
			display := pow.BlockHashHex(d.Header80)
			if bs.Policy.IsInvalid(display) {
				return 0, false, fmt.Errorf("headers: block %s… is marked invalid", display[:12])
			}
		}
	}
	validateFork := func(forkAt int64) error {
		return consensus.ValidateHeadersOnFork(j, p, decoded, nowUnix, forkAt)
	}
	if err := prepareHeadersForConnectValidated(j, aux, decoded, bs, req, validateFork); err != nil {
		return 0, false, err
	}
	if tipNow, terr := j.TipHeight(); terr == nil && tipNow < tipBefore {
		// A reorg just truncated the journal. If the branch is not appended below,
		// say so: several callers drop this error and the tip looked merely stuck.
		defer func() {
			if err != nil {
				applog.Line("headers", fmt.Sprintf("reorg truncated headers %d -> %d but the new branch was not appended: %v", tipBefore, tipNow, err))
			}
		}()
	}
	if err := consensus.ValidateHeaders(j, p, decoded, nowUnix); err != nil {
		if rewound, rerr := maybeRewindOnBadNBits(j, aux, p, bs, err); rewound {
			return 0, false, rerr
		}
		if rewound, rerr := maybeRewindOnAuxpowRuleMismatch(j, aux, p, bs, err); rewound {
			return 0, false, rerr
		}
		if rewound, rerr := maybeRewindOnInvalidAuxPow(j, aux, p, bs, err); rewound {
			return 0, false, rerr
		}
		if rewound, rerr := maybeRewindOnCheckpointMismatch(j, aux, p, bs, err); rewound {
			return 0, false, rerr
		}
		return 0, false, err
	}
	if aux != nil {
		headerCount, err := j.Count()
		if err != nil {
			return 0, false, err
		}
		if err := aux.EnsureRecordCount(headerCount); err != nil {
			return 0, false, fmt.Errorf("header aux align: %w", err)
		}
	}
	hdrBatch := make([]byte, len(decoded)*80)
	for k, d := range decoded {
		if len(d.Header80) != 80 {
			return 0, false, fmt.Errorf("header %d: bad len %d", k, len(d.Header80))
		}
		copy(hdrBatch[k*80:], d.Header80)
	}
	if err := j.AppendWireHeaderBatch(hdrBatch); err != nil {
		return 0, false, err
	}
	if bs != nil && bs.ChainWork != nil {
		if batchWork, err := incomingChainWork(decoded); err == nil {
			bs.ChainWork.Extend(tipBefore, tipBefore+int64(len(decoded)), batchWork)
		}
	}
	if aux != nil {
		auxBlobs := make([][]byte, len(decoded))
		for k, d := range decoded {
			if d.Aux != nil {
				auxBlobs[k], err = wire.SerializeAuxPow(d.Aux)
				if err != nil {
					return 0, false, fmt.Errorf("header %d aux serialize: %w", k, err)
				}
			}
		}
		if err := aux.AppendEntries(auxBlobs); err != nil {
			return 0, false, err
		}
	}
	maybeClearPostAuxEraStallHint(p.Net, tipBefore+int64(len(decoded)))
	return len(decoded), len(decoded) < 2000, nil
}
