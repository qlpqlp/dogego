// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"sort"
	"sync"
	"time"

	"dogego/p2p"
)

const (
	blockPeerCooldownDial        = 12 * time.Second
	blockPeerCooldownSession     = 3 * time.Minute
	blockPeerCooldownReject      = 10 * time.Minute
	// Soft session blips (EOF / peer reset mid-getdata) during deep body IBD must not
	// quarantine the whole mesh for minutes - that emptied assist after one bad batch.
	blockPeerCooldownSessionSoft = 25 * time.Second
	// Wrong-network / wire desync (bad magic after handshake): matches 7d BanManager ban
	// so scorer cooldown still holds if ban hooks are unset (tests).
	blockPeerCooldownWrongNet = 7 * 24 * time.Hour
	// Early drop: handshake completed, then the peer closed the link within seconds
	// without delivering a header or block (Core disconnecting us on policy, a full
	// peer slot table, a one-way relay). The soft 25s cooldown redialed such peers
	// every maintainer tick for hours. Doubles per consecutive early drop.
	blockPeerCooldownEarlyDrop = 10 * time.Minute
	blockPeerEarlyDropMaxShift = 4
	// relayEarlyDropWindow is how soon after connect a remote close counts as early.
	relayEarlyDropWindow = 20 * time.Second
	blockPeerScoreSuccessWeight  = 10
	blockPeerScoreFailurePenalty = 25
	// blockPeerScoreRateWeight maps recent blk/sec (ibdPeerDeliveryWindow) to rank score.
	blockPeerScoreRateWeight = 500
	// Priority peers: recent delivery rate above this (blk/s) and enough samples.
	blockPeerPriorityMinRate   = 0.5
	blockPeerPriorityMinBlocks = 8
	blockPeerPriorityMaxShare  = 4
)

type blockPeerEntry struct {
	score       int
	blocks      int64
	failures    int
	lastOK      time.Time
	cooldownTo  time.Time
	services    uint64
	startHeight int32
	deliveries  []laneDeliverySample
	// earlyDrops counts consecutive sessions the peer closed right after connect.
	earlyDrops int
}

// BlockPeerScorer ranks dial targets for block download (Core-style prefer productive peers).
type BlockPeerScorer struct {
	mu      sync.Mutex
	entries map[string]*blockPeerEntry
	dirty   bool
}

func NewBlockPeerScorer() *BlockPeerScorer {
	return &BlockPeerScorer{entries: make(map[string]*blockPeerEntry)}
}

func (s *BlockPeerScorer) entry(addr string) *blockPeerEntry {
	e, ok := s.entries[addr]
	if !ok {
		// Make room before insert so a brand-new peer is not immediately pruned as coldest
		// (lastOK zero). That froze assist learning after ~500 dials.
		if len(s.entries) >= maxBlockPeerScoresInMemory {
			s.pruneLocked()
		}
		e = &blockPeerEntry{lastOK: time.Now()}
		s.entries[addr] = e
		if len(s.entries) > maxBlockPeerScoresInMemory {
			s.pruneLocked()
		}
	}
	return e
}

const maxBlockPeerScoresInMemory = 500

// pruneLocked drops coldest peers when the in-memory map exceeds the disk cap.
func (s *BlockPeerScorer) pruneLocked() {
	if s == nil || len(s.entries) <= maxBlockPeerScoresInMemory {
		return
	}
	type row struct {
		addr string
		ok   time.Time
	}
	rows := make([]row, 0, len(s.entries))
	for a, e := range s.entries {
		rows = append(rows, row{addr: a, ok: e.lastOK})
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].ok.Before(rows[j].ok)
	})
	drop := len(rows) - maxBlockPeerScoresInMemory
	for i := 0; i < drop; i++ {
		delete(s.entries, rows[i].addr)
	}
	s.dirty = true
}

// NoteDialFailure records a failed TCP connect or handshake (short cooldown).
func (s *BlockPeerScorer) NoteDialFailure(addr string) {
	if s == nil || addr == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	e.failures++
	// Dial storms during IBD must not drive unreachable hosts to -200; keep a shallow
	// floor so DialableOrder can still retry after the short cooldown.
	pen := blockPeerScoreFailurePenalty / 4
	if e.blocks == 0 {
		pen = blockPeerScoreFailurePenalty / 8
	}
	e.score -= pen
	if e.score < -80 {
		e.score = -80
	}
	until := time.Now().Add(blockPeerCooldownDial)
	if until.After(e.cooldownTo) {
		e.cooldownTo = until
	}
	s.dirty = true
}

// NoteStubBlock records an undersized block payload from a peer (pruned/stub getdata response).
func (s *BlockPeerScorer) NoteStubBlock(addr string) {
	if s == nil || addr == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	e.failures++
	e.score -= blockPeerScoreFailurePenalty * 2
	if e.score < -500 {
		e.score = -500
	}
	until := time.Now().Add(blockPeerCooldownReject)
	if until.After(e.cooldownTo) {
		e.cooldownTo = until
	}
	s.dirty = true
}

// NoteSessionFailure records EOF/timeout/reject during block fetch.
// hard=true uses a long quarantine; soft (EOF/reset mid-batch) uses a brief pause so IBD
// can rotate without emptying the assist candidate pool.
func (s *BlockPeerScorer) NoteSessionFailure(addr string, hard bool) {
	if s == nil || addr == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	e.failures++
	e.score -= blockPeerScoreFailurePenalty
	if e.score < -500 {
		e.score = -500
	}
	cd := blockPeerCooldownSessionSoft
	if hard {
		cd = blockPeerCooldownReject
	}
	until := time.Now().Add(cd)
	if until.After(e.cooldownTo) {
		e.cooldownTo = until
	}
	s.dirty = true
}

// NoteEarlyDisconnect records a peer that closed the link shortly after the
// handshake without serving anything. Cooldown doubles per consecutive early drop
// (10m, 20m, 40m, 80m, 160m) and resets on the next delivered header or block.
// Returns the cooldown applied.
func (s *BlockPeerScorer) NoteEarlyDisconnect(addr string) time.Duration {
	if s == nil || addr == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	e.failures++
	e.score -= blockPeerScoreFailurePenalty
	if e.score < -500 {
		e.score = -500
	}
	shift := e.earlyDrops
	if shift > blockPeerEarlyDropMaxShift {
		shift = blockPeerEarlyDropMaxShift
	}
	e.earlyDrops++
	cd := blockPeerCooldownEarlyDrop << uint(shift)
	until := time.Now().Add(cd)
	if until.After(e.cooldownTo) {
		e.cooldownTo = until
	}
	s.dirty = true
	return cd
}

// InCooldown reports whether addr is quarantined right now.
func (s *BlockPeerScorer) InCooldown(addr string) bool {
	if s == nil || addr == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[addr]
	if !ok || e.cooldownTo.IsZero() {
		return false
	}
	return time.Now().Before(e.cooldownTo)
}

// EarlyDrops returns the consecutive early-disconnect count for addr (tests / diagnostics).
func (s *BlockPeerScorer) EarlyDrops(addr string) int {
	if s == nil || addr == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[addr]; ok {
		return e.earlyDrops
	}
	return 0
}

// NoteWrongNetworkMagic quarantines a peer that framed responses with the wrong P2P magic
// (or desynced wire). Longer than a normal hard reject so assist workers stop spinning.
func (s *BlockPeerScorer) NoteWrongNetworkMagic(addr string) {
	if s == nil || addr == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	e.failures++
	e.score -= blockPeerScoreFailurePenalty * 2
	if e.score < -500 {
		e.score = -500
	}
	until := time.Now().Add(blockPeerCooldownWrongNet)
	if until.After(e.cooldownTo) {
		e.cooldownTo = until
	}
	s.dirty = true
}

// NoteHeadersDelivered boosts peers that returned validated header batches.
func (s *BlockPeerScorer) NoteHeadersDelivered(addr string, n int) {
	if s == nil || addr == "" || n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	e.lastOK = time.Now()
	e.score += n * (blockPeerScoreSuccessWeight / 2)
	if e.score > 10000 {
		e.score = 10000
	}
	e.cooldownTo = time.Time{}
	e.earlyDrops = 0
	s.dirty = true
}

// NotePeerHandshake records NODE_* services and start height from a successful version handshake.
func (s *BlockPeerScorer) NotePeerHandshake(addr string, services uint64, startHeight int32) {
	if s == nil || addr == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	e.services = services
	e.startHeight = startHeight
	s.dirty = true
}

func (e *blockPeerEntry) trimDeliveriesLocked(now time.Time) {
	if len(e.deliveries) == 0 {
		return
	}
	cut := 0
	for cut < len(e.deliveries) && now.Sub(e.deliveries[cut].at) > ibdPeerDeliveryWindow {
		cut++
	}
	if cut > 0 {
		e.deliveries = append([]laneDeliverySample(nil), e.deliveries[cut:]...)
	}
}

func (e *blockPeerEntry) deliveryRateLocked(now time.Time) float64 {
	e.trimDeliveriesLocked(now)
	if len(e.deliveries) == 0 {
		return 0
	}
	total := 0
	for _, sm := range e.deliveries {
		total += sm.n
	}
	elapsed := now.Sub(e.deliveries[0].at)
	if elapsed < time.Second {
		elapsed = time.Second
	}
	return float64(total) / elapsed.Seconds()
}

func (e *blockPeerEntry) refreshScoreFromDeliveriesLocked(now time.Time) {
	rate := e.deliveryRateLocked(now)
	score := int(rate * blockPeerScoreRateWeight)
	if score > 10000 {
		score = 10000
	}
	e.score = score
}

// NoteBlocksDelivered boosts peers that returned full block payloads.
func (s *BlockPeerScorer) NoteBlocksDelivered(addr string, n int) {
	if s == nil || addr == "" || n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(addr)
	now := time.Now()
	e.blocks += int64(n)
	e.lastOK = now
	e.deliveries = append(e.deliveries, laneDeliverySample{at: now, n: n})
	e.refreshScoreFromDeliveriesLocked(now)
	e.cooldownTo = time.Time{}
	e.earlyDrops = 0
	s.dirty = true
}

// BlockPeerStats is a snapshot of scorer state for one address (RPC / dashboard).
type BlockPeerStats struct {
	Score      int
	Blocks     int64
	Failures   int
	InCooldown bool
	Priority   bool
	Rate       float64
}

// Stats returns scorer data for addr when known.
func (s *BlockPeerScorer) Stats(addr string) (BlockPeerStats, bool) {
	if s == nil || addr == "" {
		return BlockPeerStats{}, false
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[addr]
	if !ok {
		return BlockPeerStats{}, false
	}
	rate := e.deliveryRateLocked(now)
	return BlockPeerStats{
		Score:      e.score,
		Blocks:     e.blocks,
		Failures:   e.failures,
		InCooldown: !e.cooldownTo.IsZero() && now.Before(e.cooldownTo),
		Priority:   e.isPriorityLocked(now),
		Rate:       rate,
	}, true
}

// PriorityAddrs returns hot peers by recent delivery rate (sticky IBD preference).
// These peers delivered many blocks quickly in the EWMA window and should be reused first.
func (s *BlockPeerScorer) PriorityAddrs(limit int) []string {
	if s == nil || limit <= 0 {
		return nil
	}
	now := time.Now()
	type row struct {
		addr string
		rate float64
		n    int64
	}
	s.mu.Lock()
	rows := make([]row, 0, len(s.entries))
	for addr, e := range s.entries {
		if e == nil || !e.isPriorityLocked(now) {
			continue
		}
		if !e.cooldownTo.IsZero() && now.Before(e.cooldownTo) {
			continue
		}
		if peerAddrBanned(addr) {
			continue
		}
		rows = append(rows, row{addr: addr, rate: e.deliveryRateLocked(now), n: e.blocks})
	}
	s.mu.Unlock()
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].rate != rows[j].rate {
			return rows[i].rate > rows[j].rate
		}
		return rows[i].n > rows[j].n
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.addr
	}
	return out
}

func (e *blockPeerEntry) isPriorityLocked(now time.Time) bool {
	if e == nil {
		return false
	}
	e.trimDeliveriesLocked(now)
	total := 0
	for _, sm := range e.deliveries {
		total += sm.n
	}
	if total < blockPeerPriorityMinBlocks {
		return false
	}
	return e.deliveryRateLocked(now) >= blockPeerPriorityMinRate
}

// TopPeers returns up to n highest-scored addresses (any cooldown state).
func (s *BlockPeerScorer) TopPeers(n int) []struct {
	Addr   string
	Score  int
	Blocks int64
} {
	if s == nil || n <= 0 {
		return nil
	}
	type row struct {
		addr   string
		score  int
		blocks int64
	}
	s.mu.Lock()
	rows := make([]row, 0, len(s.entries))
	for addr, e := range s.entries {
		rows = append(rows, row{addr: addr, score: e.score, blocks: e.blocks})
	}
	s.mu.Unlock()
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].score != rows[j].score {
			return rows[i].score > rows[j].score
		}
		return rows[i].blocks > rows[j].blocks
	})
	if len(rows) > n {
		rows = rows[:n]
	}
	out := make([]struct {
		Addr   string
		Score  int
		Blocks int64
	}, len(rows))
	for i, r := range rows {
		out[i].Addr = r.addr
		out[i].Score = r.score
		out[i].Blocks = r.blocks
	}
	return out
}

// DialableOrder returns best-first peers, preferring addresses not in dial cooldown (Core addrman try).
// If every address is cooling down, the cooldown list is still returned so startup can proceed.
func (s *BlockPeerScorer) DialableOrder(addrs []string, exclude string) []string {
	ordered := s.OrderCandidates(addrs, exclude)
	if s == nil || len(ordered) == 0 {
		return ordered
	}
	now := time.Now()
	var ready, cooling []string
	s.mu.Lock()
	for _, a := range ordered {
		if peerAddrBanned(a) {
			continue
		}
		e := s.entries[a]
		if e == nil {
			ready = append(ready, a)
			continue
		}
		if !e.cooldownTo.IsZero() && now.Before(e.cooldownTo) {
			cooling = append(cooling, a)
		} else {
			ready = append(ready, a)
		}
	}
	s.mu.Unlock()
	var out []string
	if len(ready) > 0 {
		out = p2p.PreferIPv4First(append(ready, cooling...))
	} else {
		out = p2p.PreferIPv4First(cooling)
	}
	if dir := GlobalPeerDirectory(); dir != nil {
		out = dir.PreferHealthyAddrs(out)
	}
	return out
}

// OrderCandidates returns addrs sorted best-first, skipping exclude and peers in cooldown.
func (s *BlockPeerScorer) OrderCandidates(addrs []string, exclude string) []string {
	if len(addrs) == 0 {
		return nil
	}
	now := time.Now()
	type item struct {
		addr  string
		score int
		ok    bool
	}
	items := make([]item, 0, len(addrs))
	s.mu.Lock()
	for _, a := range addrs {
		if a == "" || a == exclude || peerAddrBanned(a) {
			continue
		}
		score := 0
		ok := true
		if e := s.entries[a]; e != nil {
			score = e.score
			ok = !(!e.cooldownTo.IsZero() && now.Before(e.cooldownTo))
		}
		items = append(items, item{addr: a, score: score, ok: ok})
	}
	s.mu.Unlock()
	sort.Slice(items, func(i, j int) bool {
		if items[i].ok != items[j].ok {
			return items[i].ok
		}
		return items[i].score > items[j].score
	})
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.addr)
	}
	return out
}

// CandidatesForWorker partitions ordered candidates across workers (round-robin on ranked list).
// wantBlockHeight >= 0 prefers full NODE_NETWORK peers for ancient block fetch (Core IBD).
// Priority (fast-delivery) peers are prepended for every worker so productive peers stay sticky.
func (s *BlockPeerScorer) CandidatesForWorker(all []string, exclude string, worker, nWorkers int, wantBlockHeight int64) []string {
	var ordered []string
	if wantBlockHeight >= 0 {
		ordered = s.DialableOrderForBlock(all, exclude, wantBlockHeight)
	} else {
		ordered = s.DialableOrder(all, exclude)
	}
	if nWorkers < 1 {
		nWorkers = 1
	}
	prios := s.PriorityAddrs(blockPeerPriorityMaxShare)
	prioSet := map[string]struct{}{}
	var head []string
	for _, a := range prios {
		if a == "" || a == exclude {
			continue
		}
		if peerAddrBanned(a) {
			continue
		}
		// Only keep priority peers that are still in the candidate set.
		found := false
		for _, c := range ordered {
			if c == a {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if _, ok := prioSet[a]; ok {
			continue
		}
		prioSet[a] = struct{}{}
		head = append(head, a)
	}
	var out []string
	out = append(out, head...)
	for i, addr := range ordered {
		if _, ok := prioSet[addr]; ok {
			continue
		}
		if i%nWorkers == worker {
			out = append(out, addr)
		}
	}
	return out
}
