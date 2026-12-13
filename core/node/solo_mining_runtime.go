// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
)

// SoloMiningRuntime starts and stops the in-process solo miner from the web dashboard.
// Testnet uses legacy scrypt. Mainnet uses AuxPoW when mine is enabled.
type SoloMiningRuntime struct {
	mu sync.Mutex

	parent context.Context
	active *atomic.Bool
	kick   chan struct{}

	cancel context.CancelFunc
	opts   SoloMinerOpts

	eligible      func() (ok bool, detail string)
	mineRequested func() bool
	payoutAddress string
	payoutSource  string
	restartNote   string

	desired    atomic.Bool
	holdReason atomic.Value // string
	tipReady   atomic.Bool
	tipChecked atomic.Bool
	waitLogged bool
}

// SoloMiningRuntimeConfig wires the solo mining controller.
type SoloMiningRuntimeConfig struct {
	Parent        context.Context
	Active        *atomic.Bool
	Kick          chan struct{}
	Eligible      func() (ok bool, detail string)
	MineRequested func() bool
	PayoutAddress string
	PayoutSource  string
	RestartNote   string
}

// NewSoloMiningRuntime builds a mining controller. Call Configure before Start.
func NewSoloMiningRuntime(c SoloMiningRuntimeConfig) *SoloMiningRuntime {
	if c.Parent == nil {
		c.Parent = context.Background()
	}
	return &SoloMiningRuntime{
		parent:        c.Parent,
		active:        c.Active,
		kick:          c.Kick,
		eligible:      c.Eligible,
		mineRequested: c.MineRequested,
		payoutAddress: strings.TrimSpace(c.PayoutAddress),
		payoutSource:  strings.TrimSpace(c.PayoutSource),
		restartNote:   c.RestartNote,
	}
}

// Configure sets RunSoloMiner dependencies (call once chain paths are ready).
func (m *SoloMiningRuntime) Configure(opts SoloMinerOpts) {
	m.mu.Lock()
	defer m.mu.Unlock()
	opts.Active = m.active
	opts.MineKick = m.kick
	m.opts = opts
	if addr := strings.TrimSpace(opts.MiningAddr); addr != "" {
		m.payoutAddress = addr
	}
	if src := strings.TrimSpace(opts.PayoutSource); src != "" {
		m.payoutSource = src
	}
}

// Start arms background solo mining. Hashing starts only after the chain is at the network tip.
func (m *SoloMiningRuntime) Start() error {
	ok, msg := m.eligibility()
	if !ok {
		if msg == "" {
			msg = "mining unavailable on this network or node mode"
		}
		return fmt.Errorf("%s", msg)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(m.opts.MiningAddr) == "" {
		return fmt.Errorf("mining address required (enable wallet or set miningaddress)")
	}
	if m.active != nil && m.active.Load() {
		return fmt.Errorf("mining already running")
	}
	m.desired.Store(true)
	m.reconcileTipGateLocked()
	return nil
}

// Stop cancels the background solo miner (or the wait-until-tip hold).
func (m *SoloMiningRuntime) Stop() error {
	wasDesired := m.desired.Swap(false)
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.waitLogged = false
	m.holdReason.Store("")
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		return nil
	}
	if wasDesired {
		return nil
	}
	if m.active != nil && m.active.Load() {
		return fmt.Errorf("mining stop already in progress")
	}
	return fmt.Errorf("mining not running")
}

// Restart stops then starts the background solo miner.
func (m *SoloMiningRuntime) Restart() error {
	_ = m.Stop()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if m.active == nil || !m.active.Load() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return m.Start()
}

// ReconcileTipGate starts hashing at the network tip and stops it if catch-up begins.
func (m *SoloMiningRuntime) ReconcileTipGate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reconcileTipGateLocked()
}

func (m *SoloMiningRuntime) reconcileTipGateLocked() {
	if !m.desired.Load() {
		m.stopMinerLocked()
		m.holdReason.Store("")
		m.waitLogged = false
		return
	}
	ready, reason := SoloMiningTipReady(m.opts)
	if !ready {
		if reason == "" {
			reason = soloMiningWaitGeneric
		}
		m.holdReason.Store(reason)
		wasRunning := m.cancel != nil || (m.active != nil && m.active.Load())
		if wasRunning {
			applog.Line("mining", "solo miner stopped: "+reason)
			m.waitLogged = true
		} else if !m.waitLogged {
			applog.Line("mining", "solo miner: "+reason)
			m.waitLogged = true
		}
		m.stopMinerLocked()
		return
	}
	m.holdReason.Store("")
	m.waitLogged = false
	if m.cancel != nil || (m.active != nil && m.active.Load()) {
		return
	}
	m.startMinerLocked()
}

func (m *SoloMiningRuntime) stopMinerLocked() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
}

func (m *SoloMiningRuntime) startMinerLocked() {
	ok, msg := m.eligibility()
	if !ok {
		if msg == "" {
			msg = "mining unavailable on this network or node mode"
		}
		applog.Line("mining", msg)
		return
	}
	if strings.TrimSpace(m.opts.MiningAddr) == "" {
		return
	}
	if m.cancel != nil {
		return
	}
	mctx, cancel := context.WithCancel(m.parent)
	m.cancel = cancel
	opts := m.opts
	opts.Active = m.active
	opts.MineKick = m.kick
	go func() {
		RunSoloMiner(mctx, opts)
		m.mu.Lock()
		if m.cancel != nil {
			m.cancel = nil
		}
		m.mu.Unlock()
	}()
}

func (m *SoloMiningRuntime) eligibility() (bool, string) {
	if m.eligible != nil {
		return m.eligible()
	}
	return false, "mining not configured"
}

func (m *SoloMiningRuntime) tipHoldReason() string {
	v := m.holdReason.Load()
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// ServiceStatus returns a dashboard service row for GET /api/services.
func (m *SoloMiningRuntime) ServiceStatus() ServiceStatus {
	active := m.active != nil && m.active.Load()
	ok, eligDetail := m.eligibility()
	mineReq := false
	if m.mineRequested != nil {
		mineReq = m.mineRequested()
	}
	desired := m.desired.Load()
	m.mu.Lock()
	opts := m.opts
	payout := m.payoutAddress
	source := m.payoutSource
	m.mu.Unlock()
	ready, waitReason := SoloMiningTipReady(opts)
	if waitReason == "" {
		waitReason = m.tipHoldReason()
	}
	detail := eligDetail
	if active {
		detail = "background solo miner active (~15s interval)"
	} else if desired && !ready {
		detail = waitReason
		if detail == "" {
			detail = soloMiningWaitGeneric
		}
	} else if desired && ready {
		detail = "starting at the network tip"
	} else if ok {
		if mineReq {
			detail = "configured (mine=true) but stopped this run"
		} else {
			detail = "stopped this run (config mine=false)"
		}
	}
	if phrase := miningPayoutPhrase(payout, source); phrase != "" {
		if detail != "" {
			detail += " · " + phrase
		} else {
			detail = phrase
		}
	}
	row := ServiceStatus{
		ID:      "mining",
		Label:   "Solo mining (background)",
		Running: active,
		Detail:  detail,
	}
	if m.restartNote != "" {
		row.RestartNote = m.restartNote
	}
	if !ok {
		row.RestartNote = eligDetail
		return row
	}
	if active || desired {
		row.CanStop = true
		row.Actions = []string{"stop", "restart"}
		if !active {
			row.CanStart = false
		}
	} else {
		row.CanStart = true
		row.Actions = []string{"start"}
	}
	return row
}
