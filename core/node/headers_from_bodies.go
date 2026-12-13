// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"fmt"
	"io"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

const (
	headersFromBodiesBatch      = 2000
	headersFromBodiesMaxBatches = 32
)

// MaybeExtendHeadersFromStoredBodies rebuilds header tip from on-disk bodies when the
// journal was truncated below stored coverage. Walks the bundled sequence after the
// current tip; does not require a high rawblocks_sync.json (that checkpoint was often
// clamped to the rewound tip and blocked recovery).
func MaybeExtendHeadersFromStoredBodies(j *store.HeaderJournal, aux *store.HeaderAuxJournal, p chain.Params, bs *BlockStoreCtx, chainDir string) (extended int, err error) {
	if j == nil || bs == nil || bs.Raw == nil {
		return 0, nil
	}
	tip, err := j.TipHeight()
	if err != nil || tip < 0 {
		return 0, err
	}
	bodyCeiling := tip
	if chainDir != "" {
		if cp, cerr := store.LoadRawBlockSyncCheckpoint(chainDir); cerr == nil && cp.ContiguousRawHeight > bodyCeiling {
			bodyCeiling = cp.ContiguousRawHeight
		}
	}
	if cont := bs.ContiguousRawHeight(); cont > bodyCeiling {
		bodyCeiling = cont
	}
	softWalk := bodyCeiling <= tip
	if softWalk {
		bodyCeiling = tip + int64(headersFromBodiesBatch*headersFromBodiesMaxBatches)
	}

	tip80, err := j.ReadHeaderAt(tip)
	if err != nil {
		return 0, err
	}
	tipHash := pow.BlockHashLE(tip80)
	seq, err := bs.Raw.OpenContiguousSeqAt(tip, tipHash)
	if err != nil {
		return 0, err
	}
	defer seq.Close()
	if _, _, _, err := seq.Next(); err != nil {
		return 0, fmt.Errorf("headers-from-bodies: tip body at %d: %w", tip, err)
	}
	wantPrev := tipHash
	now := time.Now().Unix()
	batch := make([]wire.DecodedHeader, 0, headersFromBodiesBatch)
	batches := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		pl, err := wire.EncodeHeadersPayload(batch)
		if err != nil {
			return err
		}
		n, _, err := ApplyHeadersMessage(j, aux, p, pl, now, bs)
		if err != nil {
			return err
		}
		extended += n
		batch = batch[:0]
		batches++
		return nil
	}
	for h := tip + 1; h <= bodyCeiling; h++ {
		_, _, raw, nerr := seq.Next()
		if nerr != nil {
			_ = flush()
			if errors.Is(nerr, io.EOF) || extended > 0 {
				if extended > 0 {
					applog.Line("headers", fmt.Sprintf("headers-from-bodies: extended +%d (local walk stopped: %v)", extended, nerr))
				}
				return extended, nil
			}
			return 0, nerr
		}
		if len(raw) < 80 {
			return extended, fmt.Errorf("headers-from-bodies: short body at height %d", h)
		}
		_, auxPow, derr := wire.BlockHeaderAuxFromPayload(raw)
		if derr != nil {
			_ = flush()
			return extended, fmt.Errorf("headers-from-bodies: decode height %d: %w", h, derr)
		}
		h80 := append([]byte(nil), raw[:80]...)
		var prev [32]byte
		copy(prev[:], h80[4:36])
		if prev != wantPrev {
			_ = flush()
			applog.Line("headers", fmt.Sprintf("headers-from-bodies: prev mismatch at height %d (stop; journal tip %d)", h, tip))
			return extended, nil
		}
		batch = append(batch, wire.DecodedHeader{Header80: h80, Aux: auxPow})
		wantPrev = pow.BlockHashLE(h80)
		if len(batch) >= headersFromBodiesBatch {
			if err := flush(); err != nil {
				return extended, err
			}
			applog.Line("headers", fmt.Sprintf("headers-from-bodies: extended journal to height %d", tip+int64(extended)))
			if batches >= headersFromBodiesMaxBatches {
				return extended, nil
			}
		}
	}
	if err := flush(); err != nil {
		return extended, err
	}
	if extended > 0 {
		newTip, _ := j.TipHeight()
		applog.Line("headers", fmt.Sprintf("headers-from-bodies: rebuilt %d header(s); journal tip now %d", extended, newTip))
		// Do not write ContiguousRawHeight=newTip: softWalk only proved a contiguous
		// body sequence after the prior tip, not that every height below is present.
		// Raising the checkpoint here SoftSeeded ContiguousRawHeight to the journal tip
		// while rawblocks_sync still had a hole (~383k) and froze header catch-up.
	}
	return extended, nil
}
