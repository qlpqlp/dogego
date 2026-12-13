// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"net"
	"strings"
	"sync"

	"dogego/applog"
	"dogego/rpc"
)

// Misbehavior scoring (Core CConnman::Misbehaving; 100 → ban).
const (
	misbehaviorBanThreshold  = 100
	misbehaviorDefaultBanSec = int64(86400)

	misbehaviorInvalidHeaders = 20
	misbehaviorReject         = 10
	misbehaviorInvalidBlock   = 50
	misbehaviorWitnessTx      = 20
	misbehaviorInvalidTx      = 10

	misbehaviorMaxTracked = 4096
)

// MisbehaviorTracker accumulates per-IP scores and applies setban when threshold is reached.
type MisbehaviorTracker struct {
	mu          sync.Mutex
	ban         rpc.BanManager
	pm          *PeerMgr
	scores      map[string]int
	persistPath string
}

// NewMisbehaviorTracker creates a tracker backed by the node ban manager.
func NewMisbehaviorTracker(ban rpc.BanManager) *MisbehaviorTracker {
	return &MisbehaviorTracker{
		ban:    ban,
		scores: make(map[string]int),
	}
}

// SetPeerMgr enables disconnecting misbehaving sessions (set after PeerMgr is constructed).
func (m *MisbehaviorTracker) SetPeerMgr(pm *PeerMgr) {
	if m != nil {
		m.pm = pm
	}
}

// SetPersistPath enables saving scores to path on each Note and at shutdown (best-effort).
func (m *MisbehaviorTracker) SetPersistPath(path string) {
	if m != nil {
		m.persistPath = path
	}
}

// Note adds score for addr (host:port); bans IP for misbehaviorDefaultBanSec when threshold reached.
func (m *MisbehaviorTracker) Note(addr string, amount int, reason string) {
	if m == nil || m.ban == nil || amount <= 0 || addr == "" {
		return
	}
	ip := peerHostIP(addr)
	if ip == nil {
		return
	}
	key := strings.ToLower(ip.String())
	m.mu.Lock()
	if _, ok := m.scores[key]; !ok && len(m.scores) >= misbehaviorMaxTracked {
		// Many sub-threshold IPs (address rotation): forget arbitrary old scores.
		for k := range m.scores {
			delete(m.scores, k)
			if len(m.scores) < misbehaviorMaxTracked*3/4 {
				break
			}
		}
	}
	m.scores[key] += amount
	score := m.scores[key]
	m.mu.Unlock()
	if score < misbehaviorBanThreshold {
		applog.Line("net", fmt.Sprintf("misbehavior %s +%d (%s, score %d/%d)", key, amount, reason, score, misbehaviorBanThreshold))
		if m.persistPath != "" {
			_ = SaveMisbehaviorScores(m, m.persistPath)
		}
		return
	}
	autoReason := fmt.Sprintf("auto banned: misbehavior (score %d, %s)", score, reason)
	if err := m.ban.SetBanWithReason(key, "add", misbehaviorDefaultBanSec, false, autoReason); err != nil {
		if !strings.Contains(err.Error(), "already banned") {
			applog.Line("net", "misbehavior ban failed: "+err.Error())
			return
		}
		applog.Line("net", fmt.Sprintf("misbehavior %s already banned (%s); disconnecting", key, reason))
	} else {
		applog.Line("net", fmt.Sprintf("misbehavior ban %s for %d sec (score %d): %s", key, misbehaviorDefaultBanSec, score, reason))
	}
	m.mu.Lock()
	delete(m.scores, key)
	m.mu.Unlock()
	if m.pm != nil && m.ban != nil {
		m.pm.DisconnectBanned(m.ban.IsBanned)
	}
}

// DropSaturatedScores removes scores that already reached the ban line.
// Note clears the score when it bans. A persisted value at or above the line is leftover
// from a failed re-ban and would punish the next ordinary message.
func (m *MisbehaviorTracker) DropSaturatedScores() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, v := range m.scores {
		if v >= misbehaviorBanThreshold {
			delete(m.scores, k)
			n++
		}
	}
	return n
}

// ForgetHosts drops in-progress scores for keys (lowercase IPs). Used when a policy ban is lifted.
func (m *MisbehaviorTracker) ForgetHosts(keys []string) {
	if m == nil || len(keys) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" {
			continue
		}
		delete(m.scores, k)
	}
}

// Score returns accumulated misbehavior points for addr (0 if unknown).
func (m *MisbehaviorTracker) Score(addr string) int {
	if m == nil {
		return 0
	}
	ip := peerHostIP(addr)
	if ip == nil {
		return 0
	}
	key := strings.ToLower(ip.String())
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.scores[key]
}

func peerHostIP(hostport string) net.IP {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return net.ParseIP(host)
}
