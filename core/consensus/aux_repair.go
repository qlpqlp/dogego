// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package consensus

import (
	"bytes"
	"errors"
	"fmt"

	"dogego/chain"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// StoredAuxError is a stored-header failure in the headers_aux.bin record at
// Height while the 80-byte header itself was not examined as bad.
type StoredAuxError struct {
	Height int64
	Err    error
}

func (e *StoredAuxError) Error() string { return e.Err.Error() }
func (e *StoredAuxError) Unwrap() error { return e.Err }

func storedAuxErr(h int64, err error) error {
	return &StoredAuxError{Height: h, Err: err}
}

// AsStoredAuxError reports the failing aux height when err is a StoredAuxError.
func AsStoredAuxError(err error) (int64, bool) {
	var ae *StoredAuxError
	if errors.As(err, &ae) {
		return ae.Height, true
	}
	return -1, false
}

// RepairAuxTailFromBodies rewrites headers_aux.bin records from..tip using the
// auxpow inside stored block bodies. Every record is checked against its stored
// header before anything is written; the header journal is not modified. body
// returns the stored raw block for a header hash. The caller holds the header
// chain write lock.
func RepairAuxTailFromBodies(j *store.HeaderJournal, aux *store.HeaderAuxJournal, p chain.Params, from int64, body func(hashLE [32]byte) ([]byte, error)) (int, error) {
	if j == nil || aux == nil || body == nil {
		return 0, fmt.Errorf("aux repair: missing journal or body source")
	}
	tip, err := j.TipHeight()
	if err != nil {
		return 0, err
	}
	if from < 1 || from > tip {
		return 0, fmt.Errorf("aux repair: height %d outside 1..%d", from, tip)
	}
	blobs := make([][]byte, 0, tip-from+1)
	for h := from; h <= tip; h++ {
		h80, err := j.ReadHeaderAt(h)
		if err != nil || len(h80) != 80 {
			return 0, fmt.Errorf("aux repair: header %d unreadable", h)
		}
		verLE := nVersionLE(h80)
		if !isAuxpowVersionU(verLE) {
			blobs = append(blobs, nil)
			continue
		}
		raw, err := body(pow.BlockHashLE(h80))
		if err != nil || len(raw) < 80 {
			return 0, fmt.Errorf("aux repair: no stored body for height %d", h)
		}
		if !bytes.Equal(raw[:80], h80) {
			return 0, fmt.Errorf("aux repair: stored body header mismatch at height %d", h)
		}
		_, ap, err := wire.BlockHeaderAuxFromPayload(raw)
		if err != nil || ap == nil {
			return 0, fmt.Errorf("aux repair: body %d has no auxpow: %v", h, err)
		}
		if err := checkAuxPow(h80, ap, LookupConsensus(p.Net, h)); err != nil {
			return 0, fmt.Errorf("aux repair: body %d auxpow invalid: %w", h, err)
		}
		blob, err := wire.SerializeAuxPow(ap)
		if err != nil {
			return 0, fmt.Errorf("aux repair: serialize %d: %w", h, err)
		}
		blobs = append(blobs, blob)
	}
	if err := aux.EnsureRecordCount(from); err != nil {
		return 0, err
	}
	if err := aux.AppendEntries(blobs); err != nil {
		return 0, err
	}
	return len(blobs), nil
}
