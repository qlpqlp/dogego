// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/chain"
	"dogego/mempool"
	"dogego/rpc"
	"dogego/store"
)

const soloMinerInterval = 15 * time.Second

func canEnterSoloMode(p chain.Params, j *store.HeaderJournal) bool {
	if !p.IsRebootTestnet() || j == nil {
		return false
	}
	n, err := j.Count()
	return err == nil && n > 0
}

func logSoloMode(reason string, detail error, payoutPhrase string) {
	msg := fmt.Sprintf("DogeGo: solo mode - %s", reason)
	if detail != nil {
		msg += fmt.Sprintf(" (%v)", detail)
	}
	msg += "; continuing as reboot testnet founder"
	if strings.TrimSpace(payoutPhrase) != "" {
		msg += " (" + strings.TrimSpace(payoutPhrase) + ")"
	}
	msg += " until peers supply blocks"
	fmt.Fprintln(os.Stderr, msg)
	applog.Line("net", msg)
}

// SoloMinerOpts configures the background generate loop.
type SoloMinerOpts struct {
	ChainName  string
	Journal    *store.HeaderJournal
	Aux        *store.HeaderAuxJournal
	Raw        *store.RawBlockStore
	Paths      *rpc.DataPaths
	Pool       *mempool.Pool
	TxIndex    *store.TxIndex
	MiningAddr string
	// PayoutSource is "miningaddress" or "wallet" for logs and the dashboard.
	PayoutSource string
	BlockStore   *BlockStoreCtx
	TipWait      *rpc.TipWaiter
	Active       *atomic.Bool
	// PreferGPU uses in-process OpenCL/CUDA when available.
	PreferGPU bool
	// MineKick optional; a send on this channel triggers an immediate block attempt.
	MineKick <-chan struct{}
	// HeaderCatchUp is true while local headers still trail the network tip.
	HeaderCatchUp func() bool
	// FounderSolo is true for reboot-testnet founder mode (no network chain to catch yet).
	FounderSolo func() bool
}

// RunSoloMiner periodically mines one block (legacy or AuxPoW) to the configured payout.
func RunSoloMiner(ctx context.Context, o SoloMinerOpts) {
	if o.Active != nil {
		o.Active.Store(true)
		defer o.Active.Store(false)
	}
	h160, err := rpc.P2PKHScriptFromAddress(o.ChainName, o.MiningAddr)
	if err != nil {
		applog.Line("mining", "solo miner: invalid mining address: "+err.Error())
		return
	}
	gpuNote := "CPU"
	if o.PreferGPU {
		gpuNote = "GPU preferred (CPU fallback)"
	}
	payNote := strings.TrimSpace(o.MiningAddr)
	if phrase := miningPayoutPhrase(o.MiningAddr, o.PayoutSource); phrase != "" {
		payNote = phrase
	}
	applog.Line("mining", fmt.Sprintf("solo miner active (%s, interval %s, %s)", payNote, soloMinerInterval, gpuNote))
	tick := time.NewTicker(soloMinerInterval)
	defer tick.Stop()
	var mineMu sync.Mutex
	var ibdPaused bool
	mineOne := func() {
		mineMu.Lock()
		defer mineMu.Unlock()
		// Do not hash until the chain is downloaded and at the network tip. The runtime also
		// stops this loop when catch-up starts; this skip covers the race before ctx cancel.
		if ready, reason := SoloMiningTipReady(o); !ready {
			if !ibdPaused {
				ibdPaused = true
				if reason == "" {
					reason = soloMiningWaitGeneric
				}
				applog.Line("mining", "solo miner stopped hashing: "+reason)
			}
			return
		}
		if ibdPaused {
			ibdPaused = false
			applog.Line("mining", "solo miner resumed: chain is downloaded and at the network tip")
		}
		display, backend, err := rpc.MineAndSubmitSoloBlock(o.Journal, o.Aux, o.Raw, o.Paths, o.Pool, o.TxIndex, o.ChainName, h160, rpc.SoloMineOpts{
			PreferGPU: o.PreferGPU,
			Ctx:       ctx,
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			applog.Line("mining", "solo mine: "+err.Error())
			return
		}
		applog.Line("mining", fmt.Sprintf("solo mined block %s via %s", display, backend))
		if o.TipWait != nil {
			h := int64(-1)
			if o.Journal != nil {
				if tip, err := o.Journal.TipHeight(); err == nil {
					h = tip
				}
			}
			o.TipWait.Notify(h, display)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			mineOne()
		case <-o.MineKick:
			mineOne()
		}
	}
}
