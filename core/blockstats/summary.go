// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package blockstats

import (
	"sort"
	"strings"
	"time"

	"dogego/consensus"
	"dogego/pools"
	"dogego/pow"
)

// DayPoint aggregates one UTC day.
type DayPoint struct {
	Day         string  `json:"day"`
	Unix        int64   `json:"unix"`
	Blocks      int     `json:"blocks"`
	Txs         int64   `json:"txs"`
	FeesDoge    float64 `json:"fees_doge"`
	VolumeDoge  float64 `json:"volume_doge"`
	AvgSize     float64 `json:"avg_size"`
	AvgInterval float64 `json:"avg_interval_sec"`
	HashrateHs  float64 `json:"hashrate_hs"`
	Difficulty  float64 `json:"difficulty"`
	MedianFee   float64 `json:"median_fee_per_tx_doge"`
	Partial     bool    `json:"partial,omitempty"`
}

// HourPoint aggregates one UTC hour.
type HourPoint struct {
	Unix        int64   `json:"unix"`
	Blocks      int     `json:"blocks"`
	Txs         int64   `json:"txs"`
	AvgInterval float64 `json:"avg_interval_sec"`
	MaxInterval float64 `json:"max_interval_sec"`
	FeesDoge    float64 `json:"fees_doge"`
}

// PoolShare is one slice of the "who found the blocks" bar.
type PoolShare struct {
	Name    string  `json:"name"`
	Blocks  int     `json:"blocks"`
	Share   float64 `json:"share"`
	Address string  `json:"address,omitempty"`
	Known   bool    `json:"known"`
}

// BandPoint is one transfer-size bucket.
type BandPoint struct {
	Label string  `json:"label"`
	Min   float64 `json:"min_doge"`
	Count int64   `json:"count"`
}

// RecentBlock is a compact row for the latest-blocks table.
type RecentBlock struct {
	Height   int64   `json:"height"`
	Time     int64   `json:"time"`
	Txs      uint32  `json:"txs"`
	Size     uint32  `json:"size"`
	FeesDoge float64 `json:"fees_doge"`
	Pool     string  `json:"pool"`
	Known    bool    `json:"known"`
	Interval int64   `json:"interval_sec"`
	AuxPoW   bool    `json:"auxpow"`
}

// KPI is a headline metric with its previous-period value for the delta badge.
type KPI struct {
	Value float64   `json:"value"`
	Prev  float64   `json:"prev"`
	Spark []float64 `json:"spark"`
}

// Summary is the dashboard payload.
type Summary struct {
	Tip             int64         `json:"tip"`
	TipTime         int64         `json:"tip_time"`
	Have            int64         `json:"have"`
	Window          int64         `json:"window"`
	CoveragePct     float64       `json:"coverage_pct"`
	Days            []DayPoint    `json:"days"`
	Hours           []HourPoint   `json:"hours"`
	Pools           []PoolShare   `json:"pools"`
	PoolsBlocks     int           `json:"pools_blocks"`
	PoolsIdentified int           `json:"pools_identified"`
	PoolsDays       int           `json:"pools_days"`
	Bands           []BandPoint   `json:"bands"`
	BandsBlocks     int           `json:"bands_blocks"`
	Recent          []RecentBlock `json:"recent"`
	TxPerDay        KPI           `json:"tx_per_day"`
	FeesPerDay      KPI           `json:"fees_per_day"`
	Hashrate        KPI           `json:"hashrate"`
	BlockInterval   KPI           `json:"block_interval"`
	VolumePerDay    KPI           `json:"volume_per_day"`
	BlockSize       KPI           `json:"block_size"`
	GeneratedAt     int64         `json:"generated_at"`
}

// Options bounds the summary.
type Options struct {
	Days       int // daily series length (default 90)
	HourlyDays int // hourly series length in days (default 7)
	PoolDays   int // pool share window in days (default 30)
	Recent     int // recent blocks rows (default 24)
}

func (o *Options) defaults() {
	if o.Days <= 0 {
		o.Days = 90
	}
	if o.HourlyDays <= 0 {
		o.HourlyDays = 7
	}
	if o.PoolDays <= 0 {
		o.PoolDays = 30
	}
	if o.Recent <= 0 {
		o.Recent = 24
	}
}

// Summary builds the dashboard aggregates from the ring. now is used only for
// the "current day" partial flag; buckets are keyed on header time.
func (x *Indexer) Summary(now time.Time, opt Options) Summary {
	opt.defaults()
	var out Summary
	out.GeneratedAt = now.Unix()
	if x == nil {
		return out
	}
	tip, err := x.j.TipHeight()
	if err != nil || tip < 0 {
		return out
	}
	lo := tip - Capacity + 1
	if lo < 0 {
		lo = 0
	}
	x.mu.RLock()
	recs := make([]Record, 0, tip-lo+1)
	for h := lo; h <= tip; h++ {
		r := x.recs[int(h%Capacity)]
		if r.valid() && int64(r.Height) == h {
			recs = append(recs, r)
		}
	}
	names := x.names
	x.mu.RUnlock()

	out.Tip = tip
	out.Have = int64(len(recs))
	out.Window = tip - lo + 1
	if out.Window > 0 {
		out.CoveragePct = float64(out.Have) / float64(out.Window) * 100
	}
	if len(recs) == 0 {
		return out
	}
	out.TipTime = int64(recs[len(recs)-1].Time)
	tipTime := out.TipTime
	nameOf := func(id uint16) string {
		if int(id) < len(names) {
			return names[id]
		}
		return ""
	}

	// Daily buckets (UTC), keyed by header time.
	dayStart := time.Unix(tipTime, 0).UTC().Truncate(24 * time.Hour)
	firstDay := dayStart.Add(-time.Duration(opt.Days-1) * 24 * time.Hour)
	days := make([]*dayAgg, opt.Days)
	for i := range days {
		d := firstDay.Add(time.Duration(i) * 24 * time.Hour)
		days[i] = &dayAgg{p: DayPoint{Day: d.Format("2006-01-02"), Unix: d.Unix()}}
	}
	// Hourly buckets.
	hourStart := time.Unix(tipTime, 0).UTC().Truncate(time.Hour)
	nHours := opt.HourlyDays * 24
	firstHour := hourStart.Add(-time.Duration(nHours-1) * time.Hour)
	hours := make([]*hourAgg, nHours)
	for i := range hours {
		hours[i] = &hourAgg{p: HourPoint{Unix: firstHour.Add(time.Duration(i) * time.Hour).Unix()}}
	}
	poolSince := tipTime - int64(opt.PoolDays)*86400
	poolCount := map[uint16]int{}
	poolTotal := 0
	bandSince := tipTime - 86400
	var bands [Bands]int64
	bandBlocks := 0

	for i := range recs {
		r := &recs[i]
		t := int64(r.Time)
		interval := int64(0)
		// Only consecutive heights give a real block interval; a stored-body gap
		// would otherwise look like one very long block.
		if i > 0 && recs[i-1].Height+1 == r.Height && t > int64(recs[i-1].Time) {
			interval = t - int64(recs[i-1].Time)
		}
		if di := int((t - firstDay.Unix()) / 86400); di >= 0 && di < len(days) && t >= firstDay.Unix() {
			days[di].add(r, interval)
		}
		if hi := int((t - firstHour.Unix()) / 3600); hi >= 0 && hi < len(hours) && t >= firstHour.Unix() {
			hours[hi].add(r, interval)
		}
		if t >= poolSince {
			poolCount[r.Pool]++
			poolTotal++
		}
		if t >= bandSince {
			for b := 0; b < Bands; b++ {
				bands[b] += int64(r.Bands[b])
			}
			bandBlocks++
		}
	}

	out.Days = make([]DayPoint, 0, len(days))
	for i, d := range days {
		p := d.finish()
		if i == len(days)-1 {
			p.Partial = true
		}
		out.Days = append(out.Days, p)
	}
	out.Hours = make([]HourPoint, 0, len(hours))
	for _, h := range hours {
		out.Hours = append(out.Hours, h.finish())
	}

	// Pools: known names first by count, unknown payout addresses grouped by
	// address, anything else as Unidentified.
	out.PoolsDays = opt.PoolDays
	out.PoolsBlocks = poolTotal
	type agg struct {
		name  string
		addr  string
		known bool
		n     int
	}
	byName := map[string]*agg{}
	for id, n := range poolCount {
		label := nameOf(id)
		a := agg{n: n}
		switch {
		case label == "":
			a.name = pools.Unidentified
		case strings.HasPrefix(label, "addr:"):
			a.name = label[5:]
			a.addr = label[5:]
		default:
			a.name = label
			a.known = true
		}
		if cur, ok := byName[a.name]; ok {
			cur.n += n
		} else {
			cp := a
			byName[a.name] = &cp
		}
	}
	var shares []PoolShare
	for _, a := range byName {
		if a.known {
			out.PoolsIdentified += a.n
		}
		shares = append(shares, PoolShare{Name: a.name, Blocks: a.n, Address: a.addr, Known: a.known})
	}
	sort.Slice(shares, func(i, j int) bool {
		if shares[i].Known != shares[j].Known {
			return shares[i].Known
		}
		if shares[i].Blocks != shares[j].Blocks {
			return shares[i].Blocks > shares[j].Blocks
		}
		return shares[i].Name < shares[j].Name
	})
	// Collapse the long tail of single-address unknowns into one slice so the
	// bar stays readable; keep up to 8 named slices plus "Other" and
	// "Unidentified".
	const maxSlices = 8
	var kept []PoolShare
	other := PoolShare{Name: "Other", Known: false}
	unid := PoolShare{Name: pools.Unidentified, Known: false}
	for _, s := range shares {
		switch {
		case s.Name == pools.Unidentified:
			unid.Blocks += s.Blocks
		case s.Known && len(kept) < maxSlices:
			kept = append(kept, s)
		case !s.Known && s.Address != "" && len(kept) < maxSlices && s.Blocks*100 >= poolTotal*3:
			// An unknown address with ≥3% of blocks gets its own slice.
			kept = append(kept, s)
		default:
			other.Blocks += s.Blocks
		}
	}
	if other.Blocks > 0 {
		kept = append(kept, other)
	}
	if unid.Blocks > 0 {
		kept = append(kept, unid)
	}
	for i := range kept {
		if poolTotal > 0 {
			kept[i].Share = float64(kept[i].Blocks) / float64(poolTotal) * 100
		}
	}
	out.Pools = kept

	out.BandsBlocks = bandBlocks
	out.Bands = make([]BandPoint, 0, Bands)
	for b := 0; b < Bands; b++ {
		out.Bands = append(out.Bands, BandPoint{Label: BandLabels[b], Min: BandEdges[b], Count: bands[b]})
	}

	// Recent blocks (newest first).
	n := opt.Recent
	if n > len(recs) {
		n = len(recs)
	}
	out.Recent = make([]RecentBlock, 0, n)
	for i := len(recs) - 1; i >= 0 && len(out.Recent) < n; i-- {
		r := recs[i]
		var iv int64
		if i > 0 && recs[i-1].Height+1 == r.Height {
			iv = int64(r.Time) - int64(recs[i-1].Time)
		}
		label := nameOf(r.Pool)
		known := label != "" && !strings.HasPrefix(label, "addr:")
		if strings.HasPrefix(label, "addr:") {
			label = label[5:]
		}
		if label == "" {
			label = pools.Unidentified
		}
		out.Recent = append(out.Recent, RecentBlock{
			Height:   int64(r.Height),
			Time:     int64(r.Time),
			Txs:      r.NTx,
			Size:     r.Size,
			FeesDoge: float64(r.Fees) / consensus.KoinuPerCoin,
			Pool:     label,
			Known:    known,
			Interval: iv,
			AuxPoW:   r.Flags&flagAuxPoW != 0,
		})
	}

	// KPIs: last 24h of header time vs the 24h before; sparkline = daily series.
	cur, prev := windowAgg(recs, tipTime-86400, tipTime), windowAgg(recs, tipTime-2*86400, tipTime-86400)
	spark := func(f func(DayPoint) float64) []float64 {
		s := make([]float64, 0, len(out.Days))
		for _, d := range out.Days {
			s = append(s, f(d))
		}
		return s
	}
	out.TxPerDay = KPI{Value: float64(cur.txs), Prev: float64(prev.txs), Spark: spark(func(d DayPoint) float64 { return float64(d.Txs) })}
	out.FeesPerDay = KPI{Value: cur.fees, Prev: prev.fees, Spark: spark(func(d DayPoint) float64 { return d.FeesDoge })}
	out.VolumePerDay = KPI{Value: cur.volume, Prev: prev.volume, Spark: spark(func(d DayPoint) float64 { return d.VolumeDoge })}
	out.Hashrate = KPI{Value: cur.hashrate(), Prev: prev.hashrate(), Spark: spark(func(d DayPoint) float64 { return d.HashrateHs })}
	out.BlockInterval = KPI{Value: cur.avgInterval(), Prev: prev.avgInterval(), Spark: spark(func(d DayPoint) float64 { return d.AvgInterval })}
	out.BlockSize = KPI{Value: cur.avgSize(), Prev: prev.avgSize(), Spark: spark(func(d DayPoint) float64 { return d.AvgSize })}
	return out
}

type winAgg struct {
	blocks   int
	txs      int64
	fees     float64
	volume   float64
	size     int64
	spanSec  int64
	diffSum  float64
	intervls int64
	intervN  int
}

func (w winAgg) avgInterval() float64 {
	if w.intervN == 0 {
		return 0
	}
	return float64(w.intervls) / float64(w.intervN)
}

func (w winAgg) avgSize() float64 {
	if w.blocks == 0 {
		return 0
	}
	return float64(w.size) / float64(w.blocks)
}

// hashrate estimates H/s as Σ(difficulty·2³²) / elapsed seconds (Core getnetworkhashps).
func (w winAgg) hashrate() float64 {
	if w.spanSec <= 0 || w.blocks < 2 {
		return 0
	}
	return w.diffSum * 4294967296.0 / float64(w.spanSec)
}

func windowAgg(recs []Record, from, to int64) winAgg {
	var w winAgg
	var first, last int64 = -1, -1
	for i := range recs {
		t := int64(recs[i].Time)
		if t < from || t > to {
			continue
		}
		r := &recs[i]
		w.blocks++
		w.txs += int64(r.NTx)
		w.fees += float64(r.Fees) / consensus.KoinuPerCoin
		w.volume += float64(r.OutValue) / consensus.KoinuPerCoin
		w.size += int64(r.Size)
		if d, err := pow.DifficultyFromCompact(r.Bits); err == nil {
			w.diffSum += d
		}
		if i > 0 && recs[i-1].Height+1 == r.Height && t > int64(recs[i-1].Time) {
			w.intervls += t - int64(recs[i-1].Time)
			w.intervN++
		}
		if first < 0 {
			first = t
		}
		last = t
	}
	if first >= 0 && last > first {
		w.spanSec = last - first
	}
	return w
}

type dayAgg struct {
	p        DayPoint
	size     int64
	intervls int64
	intervN  int
	diffSum  float64
	first    int64
	last     int64
	feeList  []float64
	diffLast float64
}

func (d *dayAgg) add(r *Record, interval int64) {
	t := int64(r.Time)
	d.p.Blocks++
	d.p.Txs += int64(r.NTx)
	fee := float64(r.Fees) / consensus.KoinuPerCoin
	d.p.FeesDoge += fee
	d.p.VolumeDoge += float64(r.OutValue) / consensus.KoinuPerCoin
	d.size += int64(r.Size)
	if r.NTx > 1 {
		d.feeList = append(d.feeList, fee/float64(r.NTx-1))
	}
	if interval > 0 {
		d.intervls += interval
		d.intervN++
	}
	if diff, err := pow.DifficultyFromCompact(r.Bits); err == nil {
		d.diffSum += diff
		d.diffLast = diff
	}
	if d.first == 0 || t < d.first {
		d.first = t
	}
	if t > d.last {
		d.last = t
	}
}

func (d *dayAgg) finish() DayPoint {
	p := d.p
	if p.Blocks > 0 {
		p.AvgSize = float64(d.size) / float64(p.Blocks)
	}
	if d.intervN > 0 {
		p.AvgInterval = float64(d.intervls) / float64(d.intervN)
	}
	if span := d.last - d.first; span > 0 && p.Blocks > 1 {
		p.HashrateHs = d.diffSum * 4294967296.0 / float64(span)
	}
	p.Difficulty = d.diffLast
	if len(d.feeList) > 0 {
		sort.Float64s(d.feeList)
		p.MedianFee = d.feeList[len(d.feeList)/2]
	}
	return p
}

type hourAgg struct {
	p        HourPoint
	intervls int64
	intervN  int
}

func (h *hourAgg) add(r *Record, interval int64) {
	h.p.Blocks++
	h.p.Txs += int64(r.NTx)
	h.p.FeesDoge += float64(r.Fees) / consensus.KoinuPerCoin
	if interval > 0 {
		h.intervls += interval
		h.intervN++
		if float64(interval) > h.p.MaxInterval {
			h.p.MaxInterval = float64(interval)
		}
	}
}

func (h *hourAgg) finish() HourPoint {
	p := h.p
	if h.intervN > 0 {
		p.AvgInterval = float64(h.intervls) / float64(h.intervN)
	}
	return p
}
