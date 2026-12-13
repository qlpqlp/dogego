// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"dogego/applog"
	"dogego/store"
)

// MemeBlocks-style contiguous RAM staging during body IBD: ahead bodies sit in a
// height-keyed map until tip+1 drains to PutValidated. Caps match memeblocks maxStagingBytes.
const maxDownloadStageBytes = 512 << 20

type downloadStageEntry struct {
	want    [32]byte
	payload []byte
	at      time.Time
}

// downloadStage holds out-of-order IBD bodies until the contiguous tip can advance.
type downloadStage struct {
	mu    sync.Mutex
	byH   map[int64]downloadStageEntry
	bytes int64
}

func (c *BlockStoreCtx) stage() *downloadStage {
	if c == nil {
		return nil
	}
	c.downloadStageOnce.Do(func() {
		c.downloadStage = &downloadStage{byH: make(map[int64]downloadStageEntry)}
		c.downloadDrainKick = make(chan struct{}, 1)
		// Tests drain synchronously so TempDir cleanup is not blocked by a writer loop.
		if !testing.Testing() {
			go c.downloadDrainLoop()
		}
	})
	return c.downloadStage
}

func (c *BlockStoreCtx) kickDownloadDrain() {
	if c == nil || c.downloadDrainKick == nil {
		return
	}
	select {
	case c.downloadDrainKick <- struct{}{}:
	default:
	}
}

// downloadDrainLoop is MemeBlocks writerLoop: Put tip+1 off the P2P/store worker path.
func (c *BlockStoreCtx) downloadDrainLoop() {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			_ = c.drainDownloadStage()
		case <-c.downloadDrainKick:
			_ = c.drainDownloadStage()
		}
	}
}

// downloadStageAge is how long height has sat in the RAM stage. The bool is false
// when the height is not staged.
func (c *BlockStoreCtx) downloadStageAge(height int64) (time.Duration, bool) {
	st := c.stage()
	if st == nil || height < 0 {
		return 0, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	ent, ok := st.byH[height]
	if !ok {
		return 0, false
	}
	if ent.at.IsZero() {
		// Missing stamp must not look freshly staged.
		return holeInFlightTimeout, true
	}
	return time.Since(ent.at), true
}

// dropDownloadStageHeight forgets a staged body so getdata can ask for it again.
// A hole that PutValidated cannot write must not stay in RAM forever.
func (c *BlockStoreCtx) dropDownloadStageHeight(height int64) bool {
	if c == nil || height < 0 {
		return false
	}
	st := c.downloadStage
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	ent, ok := st.byH[height]
	if !ok {
		return false
	}
	delete(st.byH, height)
	st.bytes -= int64(len(ent.payload))
	if st.bytes < 0 {
		st.bytes = 0
	}
	return true
}

// stagedHoleBlocksFetch is true while contiguous+1 is staged and still inside
// holeInFlightTimeout. After that the payload is dropped so getdata can retry.
// A write-behind rejection used to put the same body back forever, and every
// lane treated the hole as already fetched.
func (c *BlockStoreCtx) stagedHoleBlocksFetch(hole int64) bool {
	age, ok := c.downloadStageAge(hole)
	if !ok {
		return false
	}
	if age >= holeInFlightTimeout {
		if c.dropDownloadStageHeight(hole) {
			applog.Line("block", fmt.Sprintf("dropped staged body height %d after %s without a contiguous write", hole, holeInFlightTimeout))
		}
		return false
	}
	c.kickDownloadDrain()
	return true
}

// DownloadStageHas reports whether height is held in the IBD RAM stage (not yet on disk tip).
func (c *BlockStoreCtx) DownloadStageHas(height int64) bool {
	st := c.stage()
	if st == nil || height < 0 {
		return false
	}
	st.mu.Lock()
	_, ok := st.byH[height]
	st.mu.Unlock()
	return ok
}

// DownloadStageNearCapacity reports staging pressure (collapse claims to holeRace).
func (c *BlockStoreCtx) DownloadStageNearCapacity(frac float64) bool {
	st := c.stage()
	if st == nil || frac <= 0 {
		return false
	}
	st.mu.Lock()
	n := st.bytes
	st.mu.Unlock()
	return float64(n) >= float64(maxDownloadStageBytes)*frac
}

// stageOrPutDownloadedBody stages ahead bodies in RAM; tip+1 drain runs asynchronously.
func (c *BlockStoreCtx) stageOrPutDownloadedBody(want [32]byte, payload []byte, height int64) error {
	if c == nil || c.Raw == nil {
		return fmt.Errorf("block store: missing store")
	}
	if height < 0 || !BodiesBehindHeaders(c) {
		return c.putDownloadedBody(want, payload, height)
	}
	st := c.stage()
	if st == nil {
		return c.putDownloadedBody(want, payload, height)
	}

	cont := c.ContiguousRawHeight()
	if height <= cont {
		return nil
	}

	st.mu.Lock()
	if _, ok := st.byH[height]; ok {
		st.mu.Unlock()
		c.kickDownloadDrain()
		return nil
	}
	// Under staging pressure, only accept the contiguous hole (MemeBlocks).
	if st.bytes+int64(len(payload)) > maxDownloadStageBytes && height > cont+1 {
		st.mu.Unlock()
		c.kickDownloadDrain()
		return nil
	}
	cp := append([]byte(nil), payload...)
	st.byH[height] = downloadStageEntry{want: want, payload: cp, at: time.Now()}
	st.bytes += int64(len(cp))
	st.mu.Unlock()

	if testing.Testing() {
		return c.drainDownloadStage()
	}
	c.kickDownloadDrain()
	return nil
}

func (c *BlockStoreCtx) putDownloadedBody(want [32]byte, payload []byte, height int64) error {
	if err := c.Raw.PutValidated(want, payload); err != nil {
		return err
	}
	c.noteBlockStoredAtDeferred(height)
	logStoredBlockSampled(c, height, want)
	NoteBlockStoredFrontier(c, height)
	noteStagedBlockStored(1)
	return nil
}

// drainDownloadStage writes tip+1 while staged (MemeBlocks drainWriter).
func (c *BlockStoreCtx) drainDownloadStage() error {
	if c == nil || c.Raw == nil {
		return nil
	}
	st := c.downloadStage
	if st == nil {
		return nil
	}
	for {
		cont := c.ContiguousRawHeight()
		next := cont + 1
		st.mu.Lock()
		ent, ok := st.byH[next]
		if !ok {
			st.mu.Unlock()
			return nil
		}
		delete(st.byH, next)
		st.bytes -= int64(len(ent.payload))
		if st.bytes < 0 {
			st.bytes = 0
		}
		st.mu.Unlock()

		if !BodiesBehindHeaders(c) && c.Raw.HasStoredBody(ent.want, store.MinRawBlockBytes(c.chainNet(), next)) {
			c.noteBlockStoredAtDeferred(next)
			continue
		}
		if err := c.Raw.PutValidated(ent.want, ent.payload); err != nil {
			if errors.Is(err, store.ErrWriteBehindFull) {
				st.mu.Lock()
				if _, exists := st.byH[next]; !exists {
					st.byH[next] = ent
					st.bytes += int64(len(ent.payload))
				}
				st.mu.Unlock()
				return nil
			}
			// A payload that cannot be written must not sit in RAM forever.
			// Leaving it staged made claimBatch skip contiguous+1 and never re-fetch.
			applog.Line("block", fmt.Sprintf("staged body height %d dropped after write error: %v", next, err))
			return err
		}
		noteStagedBlockStored(1)
		c.noteBlockStoredAtDeferred(next)
		logStoredBlockSampled(c, next, ent.want)
		NoteBlockStoredFrontier(c, next)
	}
}
