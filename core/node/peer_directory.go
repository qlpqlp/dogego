// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dogego/chain"
)

const (
	peerDirectoryFileName = "peer_directory.json"
	peerDirectoryMaxPeers = 2000
	// Live means a current TCP session, not "seen in the addr catalog".
	peerDirectoryLiveTTL = 90 * time.Second
)

// PeerDirectoryEntry is a NodesTracker-style catalog row (real handshake / session data only).
type PeerDirectoryEntry struct {
	ID            string `json:"id"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	UserAgent     string `json:"user_agent,omitempty"`
	Client        string `json:"client,omitempty"`
	ClientVersion string `json:"client_version,omitempty"`
	Services      uint64 `json:"services_value"`
	ServicesText  string `json:"services,omitempty"`
	Blocks        int32  `json:"blocks"`
	LatencyMS     int64  `json:"latency_ms,omitempty"`
	Source        string `json:"source,omitempty"`
	Live          bool   `json:"live"`
	LastError     string `json:"last_error,omitempty"`
	FirstSeen     int64  `json:"first_seen"`
	LastSeen      int64  `json:"last_seen"`
	LastChecked   int64  `json:"last_checked"`
}

// PeerDirectoryPublic is the Analytics API shape.
type PeerDirectoryPublic struct {
	PeerDirectoryEntry
	Kind     string `json:"kind"`
	KindText string `json:"kind_text"`
	Status   string `json:"status"`
	Healthy  bool   `json:"healthy"`
}

// PeerDirectory is a realtime peer catalog for Analytics + healthy-first dialing.
type PeerDirectory struct {
	mu   sync.Mutex
	path string
	byID map[string]*PeerDirectoryEntry
}

func NewPeerDirectory(chainDir string) *PeerDirectory {
	d := &PeerDirectory{
		byID: make(map[string]*PeerDirectoryEntry),
	}
	if chainDir != "" {
		d.path = filepath.Join(chainDir, peerDirectoryFileName)
		_ = d.load()
	}
	return d
}

var (
	globalPeerDirMu sync.Mutex
	globalPeerDir   *PeerDirectory
)

// SetGlobalPeerDirectory wires the live catalog used by dial ranking + Analytics APIs.
func SetGlobalPeerDirectory(d *PeerDirectory) {
	globalPeerDirMu.Lock()
	globalPeerDir = d
	globalPeerDirMu.Unlock()
}

// GlobalPeerDirectory returns the process-wide peer catalog (may be nil before startup).
func GlobalPeerDirectory() *PeerDirectory {
	globalPeerDirMu.Lock()
	defer globalPeerDirMu.Unlock()
	return globalPeerDir
}

func (d *PeerDirectory) load() error {
	if d == nil || d.path == "" {
		return nil
	}
	b, err := os.ReadFile(d.path)
	if err != nil {
		return err
	}
	var rows []PeerDirectoryEntry
	if err := json.Unmarshal(b, &rows); err != nil {
		return err
	}
	d.byID = make(map[string]*PeerDirectoryEntry, len(rows))
	clearedLive := false
	for i := range rows {
		e := rows[i]
		if e.ID == "" {
			continue
		}
		cp := e
		if cp.Live {
			cp.Live = false
			clearedLive = true
		}
		d.byID[e.ID] = &cp
	}
	if clearedLive {
		d.persistLocked()
	}
	return nil
}

func (d *PeerDirectory) persistLocked() {
	if d == nil || d.path == "" {
		return
	}
	rows := make([]PeerDirectoryEntry, 0, len(d.byID))
	for _, e := range d.byID {
		if e != nil {
			rows = append(rows, *e)
		}
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return
	}
	tmp := d.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, d.path)
}

func peerDirectoryID(addr string) (id, host string, port int) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", "", 0
	}
	h, pStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, addr, 22556
	}
	port = 22556
	if p, err := net.LookupPort("tcp", pStr); err == nil && p > 0 {
		port = p
	}
	host = h
	if ip := net.ParseIP(h); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			host = v4.String()
		} else {
			host = ip.String()
		}
	} else {
		host = strings.ToLower(h)
	}
	if strings.Contains(host, ":") {
		id = "[" + host + "]:" + pStr
	} else {
		id = host + ":" + pStr
	}
	return id, host, port
}

func parseUAClient(ua string) (client, ver string) {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return "Unknown", ""
	}
	s := strings.Trim(ua, "/")
	parts := strings.Split(s, "/")
	if len(parts) == 0 || parts[0] == "" {
		return "Unknown", ""
	}
	nameVer := parts[0]
	if i := strings.IndexByte(nameVer, ':'); i > 0 {
		return nameVer[:i], nameVer[i+1:]
	}
	return nameVer, ""
}

func peerNodeKind(services uint64) (kind, text string) {
	if services&chain.ServiceNetwork != 0 {
		return "full", "Full node"
	}
	if services&chain.ServiceNetworkLimited != 0 {
		return "pruned", "Pruned"
	}
	if services != 0 {
		return "light", "Light"
	}
	return "unknown", "Unknown"
}

func formatPeerServices(services uint64) string {
	var parts []string
	if services&chain.ServiceNetwork != 0 {
		parts = append(parts, "NETWORK")
	}
	if services&chain.ServiceBloom != 0 {
		parts = append(parts, "BLOOM")
	}
	if services&chain.ServiceCompactFilters != 0 {
		parts = append(parts, "COMPACT_FILTERS")
	}
	if services&chain.ServiceNetworkLimited != 0 {
		parts = append(parts, "NETWORK_LIMITED")
	}
	if services&chain.ServiceDogeGoRelayCGNAT != 0 {
		parts = append(parts, "DOGEGO_RELAY")
	}
	if len(parts) == 0 {
		return "NONE"
	}
	return strings.Join(parts, "|")
}

func (d *PeerDirectory) Observe(addr string, services uint64, blocks int32, userAgent, source string, live bool, latencyMS int64, lastErr string) {
	if d == nil || addr == "" {
		return
	}
	id, host, port := peerDirectoryID(addr)
	if id == "" {
		return
	}
	now := time.Now().Unix()
	d.mu.Lock()
	defer d.mu.Unlock()
	e := d.byID[id]
	if e == nil {
		if len(d.byID) >= peerDirectoryMaxPeers {
			d.pruneLocked()
		}
		client, ver := parseUAClient(userAgent)
		e = &PeerDirectoryEntry{
			ID:            id,
			Host:          host,
			Port:          port,
			FirstSeen:     now,
			Source:        source,
			Client:        client,
			ClientVersion: ver,
		}
		d.byID[id] = e
	}
	e.LastChecked = now
	if live {
		e.Live = true
		e.LastSeen = now
		e.LastError = ""
	} else if lastErr != "" {
		e.Live = false
		e.LastError = lastErr
	}
	if services != 0 {
		e.Services = services
		e.ServicesText = formatPeerServices(services)
	}
	if blocks > 0 {
		e.Blocks = blocks
	}
	if userAgent != "" {
		e.UserAgent = userAgent
		e.Client, e.ClientVersion = parseUAClient(userAgent)
	}
	if source != "" && e.Source == "" {
		e.Source = source
	}
	if latencyMS > 0 {
		e.LatencyMS = latencyMS
	}
	d.persistLocked()
}

func (d *PeerDirectory) pruneLocked() {
	type row struct {
		id string
		t  int64
	}
	rows := make([]row, 0, len(d.byID))
	for id, e := range d.byID {
		t := e.LastSeen
		if t == 0 {
			t = e.FirstSeen
		}
		rows = append(rows, row{id: id, t: t})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].t < rows[j].t })
	drop := len(rows) - peerDirectoryMaxPeers*3/4
	if drop < 1 {
		drop = len(rows) / 4
	}
	for i := 0; i < drop && i < len(rows); i++ {
		delete(d.byID, rows[i].id)
	}
}

func peerDirectoryEntryLive(e *PeerDirectoryEntry, now int64) bool {
	if e == nil || !e.Live || e.LastSeen <= 0 {
		return false
	}
	return now-e.LastSeen <= int64(peerDirectoryLiveTTL/time.Second)
}

func (d *PeerDirectory) tipHeightLocked() int32 {
	now := time.Now().Unix()
	var hs []int32
	for _, e := range d.byID {
		if e == nil || !peerDirectoryEntryLive(e, now) || e.Blocks <= 0 {
			continue
		}
		kind, _ := peerNodeKind(e.Services)
		if kind != "full" {
			continue
		}
		hs = append(hs, e.Blocks)
	}
	// Prefer the best live full-node height (drop 2× outliers). Majority vote of stale
	// clusters (e.g. hundreds of offline rows last-seen still "live") used to report a tip
	// thousands of blocks behind connected peers.
	return robustMaxStartHeight(hs)
}

func (d *PeerDirectory) IsHealthy(addr string) bool {
	if d == nil || addr == "" {
		return false
	}
	id, _, _ := peerDirectoryID(addr)
	d.mu.Lock()
	defer d.mu.Unlock()
	e := d.byID[id]
	if e == nil {
		return false
	}
	tip := d.tipHeightLocked()
	kind, _ := peerNodeKind(e.Services)
	return peerDirectoryEntryLive(e, time.Now().Unix()) && kind == "full" && tip > 0 && e.Blocks >= tip
}

func (d *PeerDirectory) Snapshot() map[string]interface{} {
	if d == nil {
		return map[string]interface{}{"peers": []PeerDirectoryPublic{}, "stats": map[string]interface{}{}}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now().Unix()
	tip := d.tipHeightLocked()
	peers := make([]PeerDirectoryPublic, 0, len(d.byID))
	live, offline, healthy, discovered := 0, 0, 0, 0
	kindCounts := map[string]int{}
	for _, e := range d.byID {
		if e == nil {
			continue
		}
		liveNow := peerDirectoryEntryLive(e, now)
		if e.Live && !liveNow {
			e.Live = false
		}
		kind, kindText := peerNodeKind(e.Services)
		status := "offline"
		pub := *e
		pub.Live = liveNow
		if liveNow {
			status = "live"
			live++
			kindCounts[kind]++
		} else if e.LastSeen == 0 {
			status = "discovered"
			discovered++
		} else {
			offline++
		}
		isHealthy := liveNow && kind == "full" && tip > 0 && e.Blocks >= tip
		if isHealthy {
			healthy++
		}
		peers = append(peers, PeerDirectoryPublic{
			PeerDirectoryEntry: pub,
			Kind:               kind,
			KindText:           kindText,
			Status:             status,
			Healthy:            isHealthy,
		})
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].Healthy != peers[j].Healthy {
			return peers[i].Healthy
		}
		if peers[i].Live != peers[j].Live {
			return peers[i].Live
		}
		return peers[i].Blocks > peers[j].Blocks
	})
	return map[string]interface{}{
		"peers": peers,
		"stats": map[string]interface{}{
			"total":      len(peers),
			"live":       live,
			"offline":    offline,
			"discovered": discovered,
			"healthy":    healthy,
			"tip_height": tip,
			"kinds":      kindCounts,
		},
	}
}

// PreferHealthyAddrs moves known-healthy full peers to the front of dial order.
func (d *PeerDirectory) PreferHealthyAddrs(addrs []string) []string {
	if d == nil || len(addrs) < 2 {
		return addrs
	}
	var healthy, other []string
	for _, a := range addrs {
		if d.IsHealthy(a) {
			healthy = append(healthy, a)
		} else {
			other = append(other, a)
		}
	}
	if len(healthy) == 0 {
		return addrs
	}
	return append(healthy, other...)
}
