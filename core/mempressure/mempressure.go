// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

// Package mempressure keeps the DogeGo process under a fraction of system RAM so the
// host stays interactive during IBD. Soft pressure trims caches; hard pressure throttles
// in-flight body fetch budgets. Wallet send, header attach, and hole getdata stay alive.
package mempressure

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
)

const (
	// CapPercent is the hard ceiling for this process vs total physical RAM.
	CapPercent = 62
	// SoftPercent starts cache/write-behind trim before the hard ceiling.
	SoftPercent = 45
	PollEvery   = 5 * time.Second
	LogCooldown = 45 * time.Second

	// Default write-behind budgets under pressure (bytes).
	WriteBehindSoftMax = 128 << 20 // 128 MiB
	WriteBehindHardMax = 64 << 20  // 64 MiB
	WriteBehindNormal  = 512 << 20 // matches store default
)

// Level is the current process RAM pressure tier.
type Level int

const (
	LevelOK Level = iota
	LevelSoft
	LevelHard
)

// Snapshot is exposed on /api/summary for the dashboard banner.
type Snapshot struct {
	Active              bool    `json:"active"`
	Level               string  `json:"level"` // ok | soft | hard
	Profile             string  `json:"profile,omitempty"`
	ProcessRSSBytes     int64   `json:"process_rss_bytes"`
	TotalBytes          int64   `json:"total_bytes"`
	AvailableBytes      int64   `json:"available_bytes"`
	MachineBudgetBytes  int64   `json:"machine_budget_bytes"`
	InstanceBudgetBytes int64   `json:"instance_budget_bytes"`
	CapBytes            int64   `json:"cap_bytes"`
	UsedPercent         float64 `json:"used_percent"` // process RSS / total * 100
	CapPercent          int     `json:"cap_percent"`
	HeapLiveBytes       int64   `json:"heap_live_bytes"`
	HeapAllocBytes      int64   `json:"heap_alloc_bytes"`
	GCCPUPercent        float64 `json:"gc_cpu_percent"`
	GCPauseSeconds      float64 `json:"gc_pause_seconds"`
	PebbleCacheBytes    int64   `json:"pebble_cache_bytes"`
	UTXOWorkingSetBytes int64   `json:"utxo_working_set_bytes"`
	WriteBehindBytes    int64   `json:"write_behind_bytes"`
	DownloadInFlight    int     `json:"download_in_flight"`
	IndexLag            int64   `json:"index_lag"`
	Workers             int     `json:"workers"`
	LastFlushMS         int64   `json:"last_flush_ms"`
	PeerProcesses       int     `json:"peer_processes"`
	Throttle            string  `json:"throttle,omitempty"`
	LastFlushError      string  `json:"last_flush_error,omitempty"`
	Message             string  `json:"message,omitempty"`
	Advice              string  `json:"advice,omitempty"`
}

// LiveStats is what the node can measure for the dashboard. Zero means unknown.
type LiveStats struct {
	WriteBehindBytes    int64
	UTXOWorkingSetBytes int64
	PebbleCacheBytes    int64
	DownloadInFlight    int
	IndexLag            int64
	Workers             int
}

// Hooks let the node trim secondary RAM users without pausing wallet send or hole getdata.
type Hooks struct {
	// SetLevel reports 0=ok, 1=soft, 2=hard (IBD peer budgets throttle on soft/hard).
	SetLevel func(level int)
	// SetDBCacheMB temporarily lowers the UTXO flush budget (nil = skip).
	SetDBCacheMB func(mb int)
	// BaselineDBCacheMB is restored when pressure clears (0 = leave alone).
	BaselineDBCacheMB int
	// SetWriteBehindMaxBytes lowers the IBD RAM ingest buffer (nil = skip).
	SetWriteBehindMaxBytes func(maxBytes int64)
	// FlushWriteBehind is retained for API compat but MUST NOT be used mid-run
	// (Flush/Close froze the process). Ignored by applyLevel.
	FlushWriteBehind func()
	// FlushWorkingSet forces a UTXO working-set flush under hard pressure so live
	// heap can shrink. Soft pressure must not call this (fsync stalls RPC).
	FlushWorkingSet func()
	// TrimWorkingSet drops clean UTXO read-through coins under soft pressure without
	// a durable flush (keeps RPC responsive while reclaiming staged inputs).
	TrimWorkingSet func()
	// CatchUpNeeds reports pipelines still short of the tip. Soft pressure keeps
	// RAM for those and only trims pipelines that have caught up. Nil means the
	// old trim-everything soft behavior. Hard pressure still spills, on every OS.
	CatchUpNeeds func() CatchUpNeeds
	// ReclaimableBytes is what hard pressure can spill right now: the coin
	// working set plus block bodies queued for disk. The rest of the process is
	// fixed, and the ceiling is never set under it. Called every poll, so it
	// must be cheap. Nil counts as zero.
	ReclaimableBytes func() int64
	// Stats feeds the dashboard. Nil leaves those fields at zero.
	Stats func() LiveStats
}

// CatchUpNeeds is which sync pipelines are still short of the chain tip.
type CatchUpNeeds struct {
	Headers bool
	Bodies  bool
	UTXO    bool
	Index   bool
}

type state struct {
	mu          sync.Mutex
	level       Level
	rss         int64
	total       int64
	capBytes    int64
	usedPct     float64
	lastLog     time.Time
	relaxAt     time.Time
	hooks       Hooks
	softDBCache int
	lastNeeds   string
}

var global atomic.Pointer[state]

// configuredCapBytes is the operator's process_ram_mb (0 = unset). When set it is the
// ceiling: the governor never raises the Go memory limit above it.
var configuredCapBytes atomic.Int64

// SetConfiguredCapBytes records an explicit process_ram_mb (bytes; 0 clears it).
func SetConfiguredCapBytes(b int64) {
	if b < 0 {
		b = 0
	}
	configuredCapBytes.Store(b)
}

// SetShareCap installs the cross-process budget callback. The governor calls it
// with this process RSS, host RAM, and the floor this process needs to keep
// working (FloorClaim). A return below the solo ceiling becomes this process's
// cap. The callback must not return less than floor unless an explicit
// process_ram_mb is lower. Nil is ignored.
func SetShareCap(fn func(rss, total, floor int64) int64) {
	if fn == nil {
		return
	}
	shareCap.Store(fn)
}

var shareCap atomic.Value // func(int64, int64, int64) int64

type hostView struct {
	available int64
	machine   int64
	profile   string
	peers     int
}

var (
	hostViewPub  atomic.Pointer[hostView]
	lastThrottle atomic.Value // string
	lastFlushMS  atomic.Int64
	lastFlushErr atomic.Value // string
)

// NoteHostMemory records the budget the share callback just computed.
func NoteHostMemory(available, machine int64, profile string, peers int) {
	if peers < 1 {
		peers = 1
	}
	hostViewPub.Store(&hostView{
		available: available,
		machine:   machine,
		profile:   profile,
		peers:     peers,
	})
}

// NoteFlush records one finished UTXO working-set flush. Overlapping flushes
// must not call this for a second run that never started.
func NoteFlush(d time.Duration, err error) {
	ms := d.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	lastFlushMS.Store(ms)
	if err != nil {
		lastFlushErr.Store(err.Error())
		return
	}
	lastFlushErr.Store("")
}

func publishedProfile() string {
	v := hostViewPub.Load()
	if v == nil || v.profile == "" {
		return ""
	}
	return v.profile
}

// effectiveCapBytes is CapPercent of total RAM, lowered to the configured cap when set.
func effectiveCapBytes(total int64) int64 {
	capBytes := total * int64(CapPercent) / 100
	if c := configuredCapBytes.Load(); c > 0 && c < capBytes {
		capBytes = c
	}
	return capBytes
}

// UpdateHooks replaces trim callbacks after stores are opened (Start may run earlier).
func UpdateHooks(hooks Hooks) {
	st := global.Load()
	if st == nil {
		Start(hooks)
		return
	}
	st.mu.Lock()
	st.hooks = hooks
	if hooks.BaselineDBCacheMB > 0 {
		st.softDBCache = minDBCacheMB(hooks.BaselineDBCacheMB)
	}
	st.mu.Unlock()
}

// Start polls process RSS vs total RAM and applies soft/hard trim. Safe to call once.
func Start(hooks Hooks) {
	st := &state{hooks: hooks, softDBCache: minDBCacheMB(hooks.BaselineDBCacheMB)}
	if st.softDBCache < 256 {
		st.softDBCache = 256
	}
	global.Store(st)
	st.poll()
	go func() {
		t := time.NewTicker(PollEvery)
		defer t.Stop()
		for range t.C {
			st.poll()
		}
	}()
}

// goMemoryLimitFor is the Go runtime memory limit for a process cap: 90%, leaving
// headroom for non-heap RSS so the hard tier is a real emergency, not steady state.
func goMemoryLimitFor(capBytes int64) int64 {
	if capBytes <= 0 {
		return capBytes
	}
	return capBytes * 9 / 10
}

// memoryLimitFor is goMemoryLimitFor, kept above the live heap.
//
// The collector cannot free live objects. A limit under the live heap only makes
// it run back to back (Go caps that at half of every CPU) while memory stays
// where it was. Only a chainstate flush lowers the live heap, and the hard tier
// and the heap guard trigger that from RSS and live heap, not from this limit.
// A quarter above live keeps garbage bounded without a collection per block.
func memoryLimitFor(capBytes, liveHeap int64) int64 {
	limit := goMemoryLimitFor(capBytes)
	if liveHeap <= 0 || limit <= 0 {
		return limit
	}
	if need := liveHeap + liveHeap/4; limit < need {
		limit = need
	}
	return limit
}

// heapLiveBytes is the heap the last collection found reachable (0 if unknown).
func heapLiveBytes() int64 {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return int64(s[0].Value.Uint64())
}

func minDBCacheMB(baseline int) int {
	if baseline <= 0 {
		return 256
	}
	// Soft tier: about a quarter of baseline, capped so IBD cannot keep multi-GiB UTXO cache
	// while the host is already under pressure.
	n := baseline / 4
	if n < 256 {
		n = 256
	}
	if n > 1024 {
		n = 1024
	}
	if n > baseline {
		n = baseline
	}
	return n
}

func (st *state) poll() {
	if st == nil {
		return
	}
	total := systemTotalMemoryBytes()
	rss := processRSSBytes()
	if total <= 0 {
		return
	}
	if rss < 0 {
		// Host size is known but this platform cannot read process RSS.
		// Still pin the Go heap so auto dbcache is not the only guard.
		debug.SetMemoryLimit(goMemoryLimitFor(effectiveCapBytes(total)))
		return
	}
	st.mu.Lock()
	hookSnap := st.hooks
	st.mu.Unlock()
	reclaimable := int64(0)
	if hookSnap.ReclaimableBytes != nil {
		reclaimable = hookSnap.ReclaimableBytes()
	}
	collectible := collectibleHeapBytes()
	liveHeap := heapLiveBytes()
	floor := FloorClaim(FixedBytes(rss, liveHeap, reclaimable, collectible))

	capBytes := effectiveCapBytes(total)
	if fn, ok := shareCap.Load().(func(int64, int64, int64) int64); ok && fn != nil {
		if shared := fn(rss, total, floor); shared > 0 && shared < capBytes {
			capBytes = shared
		}
	}
	if hostViewPub.Load() == nil {
		avail := systemAvailableMemoryBytes()
		NoteHostMemory(avail, CombinedBudgetBytes(total, avail), ProfileName(total), 1)
	}
	usedPct := 100.0 * float64(rss) / float64(total)
	if usedPct < 0 {
		usedPct = 0
	}
	if usedPct > 100 {
		usedPct = 100
	}

	// Keep the Go memory limit under the process cap so GC engages before RSS trips hard.
	// A limit equal to the cap let the runtime grow right to it: RSS sat at the cap,
	// the tier stayed hard, and every poll forced a chainstate flush plus GC (live:
	// 1.2 GB live heap, 2.64 GiB RSS, UTXO cache pinned at its 256 MB floor).
	// The cap is never above an explicit process_ram_mb. The limit only rises past
	// 90% of the cap when the live heap alone is already there (memoryLimitFor).
	debug.SetMemoryLimit(memoryLimitFor(capBytes, liveHeap))

	softBytes := total * int64(SoftPercent) / 100
	if softBytes > capBytes*3/4 {
		softBytes = capBytes * 3 / 4
	}

	needs := CatchUpNeeds{}
	if hookSnap.CatchUpNeeds != nil {
		needs = hookSnap.CatchUpNeeds()
	}
	needsKey := fmt.Sprintf("%t%t%t%t", needs.Headers, needs.Bodies, needs.UTXO, needs.Index)

	st.mu.Lock()
	prev := st.level
	next := levelFor(rss, rss-collectible, softBytes, capBytes, prev)
	next, st.relaxAt = holdSoft(prev, next, st.relaxAt, time.Now())
	// Soft trim drops clean coins and shrinks the UTXO budget. Doing that on
	// every 5s poll, while a background index stays behind for days, flushes
	// the chainstate in a loop and the node looks stalled. Re-apply when the
	// level or the catch-up set changes. Hard still runs every poll so the
	// debounced spill can finish.
	reapply := next == LevelHard || prev != next || st.lastNeeds != needsKey
	st.lastNeeds = needsKey
	st.level = next
	st.rss = rss
	st.total = total
	st.capBytes = capBytes
	st.usedPct = usedPct
	hooks := st.hooks
	softDB := st.softDBCache
	baselineDB := hooks.BaselineDBCacheMB
	shouldLog := prev != next || (next != LevelOK && time.Since(st.lastLog) >= LogCooldown)
	if shouldLog {
		st.lastLog = time.Now()
	}
	st.mu.Unlock()

	var held string
	if reapply {
		held = applyLevel(hooks, next, softDB, baselineDB)
		if held != "" {
			lastThrottle.Store(held)
		} else if next == LevelOK {
			lastThrottle.Store("")
		}
	} else if s, ok := lastThrottle.Load().(string); ok {
		held = s
	}

	if shouldLog {
		cfgCap := configuredCapBytes.Load()
		capNote := fmt.Sprintf("%d%% of host=%.2f GiB", CapPercent, float64(total*int64(CapPercent)/100)/(1<<30))
		if cfgCap > 0 {
			capNote = fmt.Sprintf("ceiling %.2f GiB (process_ram / auto)", float64(capBytes)/(1<<30))
		}
		msg := fmt.Sprintf("RAM governor: level=%s process=%.2f GiB / total=%.2f GiB (%.1f%%, %s)",
			levelName(next), float64(rss)/(1<<30), float64(total)/(1<<30), usedPct, capNote)
		if next == LevelOK {
			applog.Line("mem", msg)
		} else if held != "" {
			applog.Line("mem", msg+"; "+held)
		} else {
			applog.Line("mem", msg+"; trimming caches, throttling IBD in-flight (wallet send + hole getdata stay up)")
		}
	}
}

// levelFor picks the tier. Hard uses raw RSS: that is what the host runs out of.
// Soft uses RSS minus heap the GC can already reclaim. The Go memory limit lets
// garbage pile up to 90% of the cap by design, so raw RSS sat above the soft line
// permanently and pinned dbcache at a quarter of its setting (live: 4.1 GiB RSS,
// 2.1 GiB live heap, coin working set ~110 MB, every prevout read from disk).
// Leaving soft needs a 5% of cap margin so the UTXO budget does not flap per poll.
func levelFor(rss, pressure, softBytes, capBytes int64, prev Level) Level {
	if rss >= capBytes {
		return LevelHard
	}
	if pressure >= softBytes {
		return LevelSoft
	}
	if prev != LevelOK && pressure >= softBytes-capBytes/20 {
		return LevelSoft
	}
	return LevelOK
}

// collectibleHeapBytes is heap held by objects the last GC found dead but the
// sweeper has not freed yet, plus allocations since that GC that are not yet
// known to be live: heap objects minus the live heap marked at the last cycle.
func collectibleHeapBytes() int64 {
	s := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/heap/live:bytes"},
	}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 || s[1].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	objs, live := s[0].Value.Uint64(), s[1].Value.Uint64()
	if objs <= live {
		return 0
	}
	return int64(objs - live)
}

func applyLevel(hooks Hooks, level Level, softDB, baselineDB int) string {
	if hooks.SetLevel != nil {
		hooks.SetLevel(int(level))
	}
	var needs CatchUpNeeds
	if hooks.CatchUpNeeds != nil {
		needs = hooks.CatchUpNeeds()
	}
	switch level {
	case LevelOK:
		ceiling := writeBehindCeiling(publishedProfile())
		if hooks.SetWriteBehindMaxBytes != nil {
			hooks.SetWriteBehindMaxBytes(ceiling)
		}
		if hooks.SetDBCacheMB != nil && baselineDB > 0 {
			hooks.SetDBCacheMB(baselineDB)
		}
		return ""
	case LevelSoft:
		// Soft: shrink write-behind to SoftMax (128 MiB) once bodies are at the
		// tip. Keeping the full 512 MiB buffer on 8 GiB hosts let PrivateUsage
		// climb past SetMemoryLimit and froze RPC. While bodies are still behind,
		// and UTXO connect is not also holding the cache, keep the download buffer.
		holdBodies := needs.Bodies && !needs.UTXO
		ceiling := writeBehindCeiling(publishedProfile())
		if hooks.SetWriteBehindMaxBytes != nil {
			if holdBodies {
				hooks.SetWriteBehindMaxBytes(ceiling)
			} else if WriteBehindSoftMax < ceiling {
				hooks.SetWriteBehindMaxBytes(WriteBehindSoftMax)
			} else {
				hooks.SetWriteBehindMaxBytes(ceiling)
			}
		}
		// Never Flush/Close mid-run: that Sync'd locator journals and froze UI + getdata.
		// While UTXO connect is behind the tip, keep the full dbcache. Cutting it
		// to a quarter and dropping clean coins made each recent block wait on disk.
		if needs.UTXO {
			if hooks.SetDBCacheMB != nil && baselineDB > 0 {
				hooks.SetDBCacheMB(baselineDB)
			}
			return "holding UTXO cache while connect is behind the tip"
		}
		if hooks.SetDBCacheMB != nil {
			hooks.SetDBCacheMB(softDB)
		}
		if hooks.TrimWorkingSet != nil {
			hooks.TrimWorkingSet()
		}
		// Do not runtime.GC / FreeOSMemory here: soft trips often near tip and caused
		// 0.5-2s WebUI freezes (stop-the-world) every few seconds.
		if holdBodies {
			return "holding block-download buffer while bodies are behind the tip"
		}
		if needs.Headers {
			return "headers still behind the tip; UTXO cache trimmed because connect has caught up"
		}
		if needs.Index {
			return "index still behind the tip; UTXO cache trimmed because connect has caught up"
		}
		return ""
	case LevelHard:
		if hooks.SetWriteBehindMaxBytes != nil {
			hooks.SetWriteBehindMaxBytes(WriteBehindHardMax)
		}
		if hooks.SetDBCacheMB != nil {
			hooks.SetDBCacheMB(256)
		}
		// Spill dirty coins to Pebble so GC can reclaim the working set. Without
		// this, live heap stays above SetMemoryLimit (observed 7-24 GiB on 8 GiB
		// hosts) and Windows kills the process while RPC stops answering.
		if hooks.FlushWorkingSet != nil {
			hooks.FlushWorkingSet()
		}
		// Hard only: one GC pass. Skip FreeOSMemory: it forces OS reclaim and
		// freezes the whole process (dashboard + RPC) for noticeable stretches.
		// At most once a minute: when hard is held by fixed caches a forced GC
		// every 5 s poll freed nothing and kept RPC at 100-400 ms per request.
		if time.Since(time.Unix(0, lastHardGC.Load())) >= hardGCMinInterval {
			lastHardGC.Store(time.Now().UnixNano())
			runtime.GC()
		}
		return "hard ceiling spills caches so the host does not run out of memory"
	default:
		return ""
	}
}

const hardGCMinInterval = time.Minute

var lastHardGC atomic.Int64

func levelName(l Level) string {
	switch l {
	case LevelSoft:
		return "soft"
	case LevelHard:
		return "hard"
	default:
		return "ok"
	}
}

// InstanceCapBytes is the ceiling the last poll applied to this process.
func InstanceCapBytes() int64 {
	st := global.Load()
	if st == nil {
		return configuredCapBytes.Load()
	}
	st.mu.Lock()
	n := st.capBytes
	st.mu.Unlock()
	if n <= 0 {
		return configuredCapBytes.Load()
	}
	return n
}

// Current returns the latest snapshot for UI/RPC (zero values when not started).
func Current() Snapshot {
	st := global.Load()
	if st == nil {
		return Snapshot{Level: "ok", CapPercent: CapPercent, Profile: publishedProfile()}
	}
	st.mu.Lock()
	level := st.level
	snap := Snapshot{
		Active:              level != LevelOK,
		Level:               levelName(level),
		ProcessRSSBytes:     st.rss,
		TotalBytes:          st.total,
		CapBytes:            st.capBytes,
		InstanceBudgetBytes: st.capBytes,
		UsedPercent:         st.usedPct,
		CapPercent:          CapPercent,
	}
	statsFn := st.hooks.Stats
	st.mu.Unlock()
	if hv := hostViewPub.Load(); hv != nil {
		snap.AvailableBytes = hv.available
		snap.MachineBudgetBytes = hv.machine
		snap.Profile = hv.profile
		snap.PeerProcesses = hv.peers
	}
	if snap.Profile == "" {
		snap.Profile = ProfileName(snap.TotalBytes)
	}
	snap.HeapLiveBytes, snap.HeapAllocBytes, snap.GCCPUPercent, snap.GCPauseSeconds = heapAndGC()
	snap.LastFlushMS = lastFlushMS.Load()
	if err, ok := lastFlushErr.Load().(string); ok {
		snap.LastFlushError = err
	}
	if msg, ok := lastThrottle.Load().(string); ok {
		snap.Throttle = msg
	}
	if statsFn != nil {
		stats := statsFn()
		snap.WriteBehindBytes = stats.WriteBehindBytes
		snap.UTXOWorkingSetBytes = stats.UTXOWorkingSetBytes
		snap.PebbleCacheBytes = stats.PebbleCacheBytes
		snap.DownloadInFlight = stats.DownloadInFlight
		snap.IndexLag = stats.IndexLag
		snap.Workers = stats.Workers
	}
	if level == LevelSoft {
		snap.Message = fmt.Sprintf("DogeGo is using %.0f%% of system RAM (soft trim at %d%%, hard cap %d%%).", snap.UsedPercent, SoftPercent, CapPercent)
		snap.Advice = "Caches are shrinking. Block download, headers, and sending transactions stay active."
		if snap.Throttle != "" {
			snap.Advice = snap.Throttle
		}
	} else if level == LevelHard {
		snap.Message = fmt.Sprintf("DogeGo hit the %d%% system RAM ceiling (now %.0f%%). In-flight downloads are throttled.", CapPercent, snap.UsedPercent)
		snap.Advice = "Close other heavy apps if the laptop still feels slow. Wallet send and sync keep priority."
	}
	return snap
}

func heapAndGC() (live, alloc int64, gcPct, pauseSec float64) {
	samples := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/sched/pauses/total/gc:seconds"},
	}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindUint64 {
		live = int64(samples[0].Value.Uint64())
	}
	if samples[1].Value.Kind() == metrics.KindUint64 {
		alloc = int64(samples[1].Value.Uint64())
	}
	if samples[4].Value.Kind() == metrics.KindFloat64 {
		pauseSec = samples[4].Value.Float64()
	}
	gcPct = gcCPUPercent(samples[2].Value, samples[3].Value)
	return live, alloc, gcPct, pauseSec
}

var gcCPUSample struct {
	mu        sync.Mutex
	gc, total float64
	pct       float64
	at        time.Time
}

func gcCPUPercent(gc, total metrics.Value) float64 {
	if gc.Kind() != metrics.KindFloat64 || total.Kind() != metrics.KindFloat64 {
		return 0
	}
	gcCPUSample.mu.Lock()
	defer gcCPUSample.mu.Unlock()
	g, tot := gc.Float64(), total.Float64()
	now := time.Now()
	if !gcCPUSample.at.IsZero() && now.Sub(gcCPUSample.at) >= time.Second {
		if d := tot - gcCPUSample.total; d > 0 {
			gcCPUSample.pct = (g - gcCPUSample.gc) / d * 100
		}
	}
	gcCPUSample.gc, gcCPUSample.total, gcCPUSample.at = g, tot, now
	return gcCPUSample.pct
}

// CapBytesForTotal returns CapPercent of total physical RAM (lowered to an explicit
// process_ram_mb when one is set), or 0 if unknown.
func CapBytesForTotal(totalBytes int64) int64 {
	if totalBytes <= 0 {
		return 0
	}
	return effectiveCapBytes(totalBytes)
}
