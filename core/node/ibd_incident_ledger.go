// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"time"
)

const ibdIncidentRingCap = 256

// ibdHeightIncident tracks one height's recovery state for logs + Analytics.
// Only real peer/network events; never invents bodies or placeholders.
type ibdHeightIncident struct {
	Height     int64  `json:"height"`
	HashHex    string `json:"hash,omitempty"`
	State      string `json:"state"`
	Peer       string `json:"peer,omitempty"`
	OpenedAt   int64  `json:"opened_at"`
	UpdatedAt  int64  `json:"updated_at"`
	FixAction  string `json:"fix_action,omitempty"`
	FilledAt   int64  `json:"filled_at,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

func (s *progressiveRawState) noteIBDIncident(height int64, hashHex, state, peer, action string) {
	if s == nil || height < 0 || state == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteIBDIncidentLocked(height, hashHex, state, peer, action)
}

func (s *progressiveRawState) noteIBDIncidentLocked(height int64, hashHex, state, peer, action string) {
	now := time.Now()
	nowUnix := now.Unix()
	var open *ibdHeightIncident
	for i := range s.ibdIncidents {
		inc := &s.ibdIncidents[i]
		if inc.Height == height && inc.FilledAt == 0 {
			open = inc
			break
		}
	}
	if open == nil {
		inc := ibdHeightIncident{
			Height:    height,
			HashHex:   hashHex,
			State:     state,
			Peer:      peer,
			OpenedAt:  nowUnix,
			UpdatedAt: nowUnix,
			FixAction: action,
		}
		s.ibdIncidents = append(s.ibdIncidents, inc)
		if len(s.ibdIncidents) > ibdIncidentRingCap {
			s.ibdIncidents = s.ibdIncidents[len(s.ibdIncidents)-ibdIncidentRingCap:]
		}
		open = &s.ibdIncidents[len(s.ibdIncidents)-1]
	} else {
		open.State = state
		open.UpdatedAt = nowUnix
		if hashHex != "" {
			open.HashHex = hashHex
		}
		if peer != "" {
			open.Peer = peer
		}
		if action != "" {
			open.FixAction = action
		}
	}
	if state == "filled" {
		open.FilledAt = nowUnix
		if open.OpenedAt > 0 {
			open.DurationMs = (nowUnix - open.OpenedAt) * 1000
		}
	}
	// Do NOT applog here: finishBatch holds s.mu and used to emit one Info line per height
	// (filled/notfound/batch_failed) → sync debug.log Write+Stat under the download lock,
	// which froze claimBatch mid-burst (live: thousands blk/min then ahead=0 for minutes).
	// Analytics still sees the ring; operators get aggregated lines from the fetch path.
}

// IBDIncidentsSnapshot returns a copy of recent height incidents (newest last).
func (s *progressiveRawState) IBDIncidentsSnapshot() []ibdHeightIncident {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ibdIncidents) == 0 {
		return nil
	}
	out := make([]ibdHeightIncident, len(s.ibdIncidents))
	copy(out, s.ibdIncidents)
	return out
}

// IBDIncidentsSummary for /api/live: open counts by state.
// TryLock + cache so LiveFeed overlays never block claimBatch (full Lock here collapsed
// IBD when the WebUI stayed open and stacked P2P snapshots).
func (s *progressiveRawState) IBDIncidentsSummary() map[string]interface{} {
	if s == nil {
		return map[string]interface{}{}
	}
	if s.mu.TryLock() {
		out := s.ibdIncidentsSummaryLocked()
		s.mu.Unlock()
		s.storeIncidentsSnap(out)
		return out
	}
	if cached := s.cachedIncidentsSnap(); cached != nil {
		return cached
	}
	return map[string]interface{}{}
}

func (s *progressiveRawState) ibdIncidentsSummaryLocked() map[string]interface{} {
	openByState := map[string]int{}
	open := 0
	oldestOpenSec := int64(0)
	now := time.Now().Unix()
	for _, inc := range s.ibdIncidents {
		if inc.FilledAt != 0 {
			continue
		}
		open++
		openByState[inc.State]++
		age := now - inc.OpenedAt
		if age > oldestOpenSec {
			oldestOpenSec = age
		}
	}
	return map[string]interface{}{
		"open":            open,
		"open_by_state":   openByState,
		"oldest_open_sec": oldestOpenSec,
		"ring_len":        len(s.ibdIncidents),
	}
}

func (s *progressiveRawState) storeIncidentsSnap(out map[string]interface{}) {
	if s == nil || out == nil {
		return
	}
	cp := cloneStringInterfaceMap(out)
	s.incidentsSnapMu.Lock()
	s.incidentsSnap = cp
	s.incidentsSnapMu.Unlock()
}

func (s *progressiveRawState) cachedIncidentsSnap() map[string]interface{} {
	if s == nil {
		return nil
	}
	s.incidentsSnapMu.RLock()
	defer s.incidentsSnapMu.RUnlock()
	if s.incidentsSnap == nil {
		return nil
	}
	return cloneStringInterfaceMap(s.incidentsSnap)
}
