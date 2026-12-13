// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dogego/ui/websecurity"
)

// Send coin control pages its coins on the server. An exchange wallet can hold
// millions of outputs on hundreds of thousands of addresses; sending them all to
// the browser and grouping there froze the page.

const (
	utxoPageDefaultLimit = 100
	utxoPageMaxLimit     = 500
	// utxoPageMaxKeys bounds "select all". A standard transaction is at most
	// 100 kB, so a few thousand inputs is already past what one send can spend.
	utxoPageMaxKeys = 5000
	utxoPageTTL     = 3 * time.Second
)

type utxoPageCoin struct {
	txid           string
	vout           uint32
	address        string
	koinu          int64
	conf           int64
	height         int64
	spendable      bool
	outpointLocked bool
	info           walletUtxoMeta
	search         string
}

type utxoPageSnapshot struct {
	key    string
	at     time.Time
	coins  []utxoPageCoin
	family []utxoPageFamily
	koinu  int64
	sorted map[string][]int32
}

type utxoPageFamily struct {
	address string
	info    walletUtxoMeta
}

var utxoPageCache struct {
	sync.Mutex
	snap *utxoPageSnapshot
}

// invalidateWalletUtxoPage drops the coin-control snapshot after a lock change.
func invalidateWalletUtxoPage() {
	utxoPageCache.Lock()
	utxoPageCache.snap = nil
	utxoPageCache.Unlock()
}

func walletUtxoPageSnapshot(cfg StartConfig) *utxoPageSnapshot {
	rows, tip, maturity, ok := collectWalletUtxoRowsFromCache(cfg)
	key := ""
	if ok {
		first := ""
		if len(rows) > 0 {
			first = rows[0].txid
		}
		key = strconv.Itoa(len(rows)) + ":" + strconv.FormatInt(tip, 10) + ":" + first
	}
	utxoPageCache.Lock()
	snap := utxoPageCache.snap
	utxoPageCache.Unlock()
	if snap != nil && ok && snap.key == key && time.Since(snap.at) < utxoPageTTL {
		return snap
	}
	snap = buildWalletUtxoPageSnapshot(cfg, rows, maturity, ok)
	snap.key = key
	utxoPageCache.Lock()
	utxoPageCache.snap = snap
	utxoPageCache.Unlock()
	return snap
}

func buildWalletUtxoPageSnapshot(cfg StartConfig, rows []walletUtxoTxRow, maturity int64, ok bool) *utxoPageSnapshot {
	snap := &utxoPageSnapshot{at: time.Now(), sorted: map[string][]int32{}}
	an := newWalletUtxoAnnotator(cfg)
	lockedFamily := familySpendLockedSet(cfg)
	mem := walletMempoolEffect(cfg)
	add := func(c utxoPageCoin) {
		c.info = an.info(c.address)
		c.outpointLocked = an.outpointLocked(c.txid, c.vout)
		if c.info.FamilyLocked || c.outpointLocked {
			c.spendable = false
		}
		c.search = strings.ToLower(c.address + " " + c.info.Label + " " + c.info.Path)
		snap.coins = append(snap.coins, c)
		snap.koinu += c.koinu
	}
	if ok {
		snap.coins = make([]utxoPageCoin, 0, len(rows))
		for _, r := range rows {
			if _, spent := mem.spent[walletSpendKey(r.txid, r.vout)]; spent {
				continue
			}
			spendable := r.confirmations >= 1 && !(r.coinbase && r.confirmations < maturity)
			if _, held := lockedFamily[r.address]; held {
				spendable = false
			}
			add(utxoPageCoin{
				txid: r.txid, vout: r.vout, address: r.address, koinu: r.valueKoinu,
				conf: r.confirmations, height: r.height, spendable: spendable,
			})
		}
	} else {
		for _, item := range walletListUnspent(cfg) {
			m, isMap := item.(map[string]interface{})
			if !isMap {
				continue
			}
			txid, _ := m["txid"].(string)
			addr, _ := m["address"].(string)
			amt, _ := m["amount"].(float64)
			conf := int64(utxoVoutNum(m["confirmations"]))
			spendable, _ := m["spendable"].(bool)
			add(utxoPageCoin{
				txid: txid, vout: utxoVoutNum(m["vout"]), address: strings.TrimSpace(addr),
				koinu: int64(math.Round(amt * 1e8)), conf: conf, spendable: spendable,
			})
		}
	}
	for addr, meta := range an.meta {
		if meta.Kind == "family" {
			snap.family = append(snap.family, utxoPageFamily{address: addr, info: meta})
		}
	}
	return snap
}

// order returns coin indexes in the requested order, cached per snapshot.
func (s *utxoPageSnapshot) order(sortKey string) []int32 {
	utxoPageCache.Lock()
	idx, ok := s.sorted[sortKey]
	utxoPageCache.Unlock()
	if ok {
		return idx
	}
	idx = make([]int32, len(s.coins))
	for i := range idx {
		idx[i] = int32(i)
	}
	c := s.coins
	tie := func(a, b int32) bool {
		if c[a].txid != c[b].txid {
			return c[a].txid < c[b].txid
		}
		return c[a].vout < c[b].vout
	}
	var less func(a, b int32) bool
	switch sortKey {
	case "amount_asc":
		less = func(a, b int32) bool {
			if c[a].koinu != c[b].koinu {
				return c[a].koinu < c[b].koinu
			}
			return tie(a, b)
		}
	case "newest":
		less = func(a, b int32) bool {
			if c[a].conf != c[b].conf {
				return c[a].conf < c[b].conf
			}
			return tie(a, b)
		}
	case "oldest":
		less = func(a, b int32) bool {
			if c[a].conf != c[b].conf {
				return c[a].conf > c[b].conf
			}
			return tie(a, b)
		}
	case "address":
		less = func(a, b int32) bool {
			if c[a].address != c[b].address {
				return c[a].address < c[b].address
			}
			if c[a].koinu != c[b].koinu {
				return c[a].koinu > c[b].koinu
			}
			return tie(a, b)
		}
	default:
		less = func(a, b int32) bool {
			if c[a].koinu != c[b].koinu {
				return c[a].koinu > c[b].koinu
			}
			return tie(a, b)
		}
	}
	sort.Slice(idx, func(i, j int) bool { return less(idx[i], idx[j]) })
	utxoPageCache.Lock()
	s.sorted[sortKey] = idx
	utxoPageCache.Unlock()
	return idx
}

type utxoPageFilter struct {
	q         string
	address   string
	minKoinu  int64
	maxKoinu  int64
	spendable bool
}

func parseUtxoPageFilter(r *http.Request) utxoPageFilter {
	q := r.URL.Query()
	f := utxoPageFilter{
		q:         strings.ToLower(strings.TrimSpace(q.Get("q"))),
		address:   strings.TrimSpace(q.Get("address")),
		minKoinu:  -1,
		maxKoinu:  -1,
		spendable: q.Get("spendable") == "1",
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("min")), 64); err == nil && v >= 0 {
		f.minKoinu = int64(math.Round(v * 1e8))
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("max")), 64); err == nil && v >= 0 {
		f.maxKoinu = int64(math.Round(v * 1e8))
	}
	return f
}

func (f utxoPageFilter) noCoinFilter() bool {
	return f.minKoinu < 0 && f.maxKoinu < 0 && !f.spendable
}

func (f utxoPageFilter) match(c *utxoPageCoin) bool {
	if f.address != "" && c.address != f.address {
		return false
	}
	if f.minKoinu >= 0 && c.koinu < f.minKoinu {
		return false
	}
	if f.maxKoinu >= 0 && c.koinu > f.maxKoinu {
		return false
	}
	if f.spendable && !c.spendable {
		return false
	}
	if f.q != "" && !strings.Contains(c.search, f.q) && !strings.HasPrefix(c.txid, f.q) {
		return false
	}
	return true
}

func utxoPageCoinJSON(c *utxoPageCoin) map[string]interface{} {
	m := map[string]interface{}{
		"txid":            c.txid,
		"vout":            c.vout,
		"address":         c.address,
		"amount":          float64(c.koinu) / 1e8,
		"confirmations":   c.conf,
		"spendable":       c.spendable,
		"outpoint_locked": c.outpointLocked,
		"family_locked":   c.info.FamilyLocked,
		"wallet_kind":     c.info.Kind,
		"wallet_label":    c.info.Label,
	}
	if c.info.Path != "" {
		m["wallet_path"] = c.info.Path
	}
	if c.info.FamilyID != "" {
		m["family_id"] = c.info.FamilyID
	}
	return m
}

type utxoPageGroup struct {
	address        string
	info           walletUtxoMeta
	koinu          int64
	count          int
	spendable      int
	spendableKoinu int64
	locked         int
	newest         int64
	oldest         int64
}

func pageBounds(r *http.Request) (offset, limit int) {
	q := r.URL.Query()
	offset, _ = strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit, _ = strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = utxoPageDefaultLimit
	}
	if limit > utxoPageMaxLimit {
		limit = utxoPageMaxLimit
	}
	return offset, limit
}

// walletUtxoPage serves one page of coins, address groups, or selectable keys.
func walletUtxoPage(cfg StartConfig, r *http.Request) map[string]interface{} {
	return utxoPageResponse(walletUtxoPageSnapshot(cfg), r)
}

func utxoPageResponse(snap *utxoPageSnapshot, r *http.Request) map[string]interface{} {
	f := parseUtxoPageFilter(r)
	sortKey := r.URL.Query().Get("sort")
	offset, limit := pageBounds(r)
	out := map[string]interface{}{
		"wallet_coins":  len(snap.coins),
		"wallet_amount": float64(snap.koinu) / 1e8,
		"offset":        offset,
		"limit":         limit,
	}
	switch r.URL.Query().Get("view") {
	case "keys":
		keys := make([]map[string]interface{}, 0, 64)
		total, truncated := 0, false
		var koinu int64
		for _, i := range snap.order(sortKey) {
			c := &snap.coins[i]
			if !c.spendable || !f.match(c) {
				continue
			}
			total++
			if len(keys) >= utxoPageMaxKeys {
				truncated = true
				continue
			}
			koinu += c.koinu
			keys = append(keys, map[string]interface{}{"txid": c.txid, "vout": c.vout, "address": c.address, "amount": float64(c.koinu) / 1e8})
		}
		out["keys"] = keys
		out["total"] = total
		out["amount"] = float64(koinu) / 1e8
		out["truncated"] = truncated
		out["max_keys"] = utxoPageMaxKeys
	case "groups":
		groups := map[string]*utxoPageGroup{}
		var order []string
		total := 0
		var koinu int64
		for i := range snap.coins {
			c := &snap.coins[i]
			if !f.match(c) {
				continue
			}
			total++
			koinu += c.koinu
			g := groups[c.address]
			if g == nil {
				g = &utxoPageGroup{address: c.address, info: c.info, newest: math.MaxInt64}
				groups[c.address] = g
				order = append(order, c.address)
			}
			g.koinu += c.koinu
			g.count++
			if c.spendable {
				g.spendable++
				g.spendableKoinu += c.koinu
			}
			if c.outpointLocked {
				g.locked++
			}
			if c.conf < g.newest {
				g.newest = c.conf
			}
			if c.conf > g.oldest {
				g.oldest = c.conf
			}
		}
		// Family wallets stay listed with no coins so they can be unlocked.
		if f.noCoinFilter() && f.address == "" {
			for _, fm := range snap.family {
				if groups[fm.address] != nil {
					continue
				}
				if f.q != "" && !strings.Contains(strings.ToLower(fm.address+" "+fm.info.Label), f.q) {
					continue
				}
				groups[fm.address] = &utxoPageGroup{address: fm.address, info: fm.info, newest: math.MaxInt64}
				order = append(order, fm.address)
			}
		}
		list := make([]*utxoPageGroup, 0, len(order))
		for _, a := range order {
			list = append(list, groups[a])
		}
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			switch sortKey {
			case "amount_asc":
				if a.koinu != b.koinu {
					return a.koinu < b.koinu
				}
			case "count":
				if a.count != b.count {
					return a.count > b.count
				}
			case "newest":
				if a.newest != b.newest {
					return a.newest < b.newest
				}
			case "oldest":
				if a.oldest != b.oldest {
					return a.oldest > b.oldest
				}
			case "address":
				return a.address < b.address
			default:
				if a.koinu != b.koinu {
					return a.koinu > b.koinu
				}
			}
			return a.address < b.address
		})
		page := make([]map[string]interface{}, 0, limit)
		for i := offset; i < len(list) && len(page) < limit; i++ {
			g := list[i]
			row := map[string]interface{}{
				"address":          g.address,
				"amount":           float64(g.koinu) / 1e8,
				"count":            g.count,
				"spendable_count":  g.spendable,
				"spendable_amount": float64(g.spendableKoinu) / 1e8,
				"locked_count":     g.locked,
				"wallet_kind":      g.info.Kind,
				"wallet_label":     g.info.Label,
				"family_locked":    g.info.FamilyLocked,
			}
			if g.info.Path != "" {
				row["wallet_path"] = g.info.Path
			}
			if g.info.FamilyID != "" {
				row["family_id"] = g.info.FamilyID
			}
			page = append(page, row)
		}
		out["groups"] = page
		out["groups_total"] = len(list)
		out["total"] = total
		out["amount"] = float64(koinu) / 1e8
	default:
		page := make([]map[string]interface{}, 0, limit)
		total := 0
		var koinu int64
		for _, i := range snap.order(sortKey) {
			c := &snap.coins[i]
			if !f.match(c) {
				continue
			}
			if total >= offset && len(page) < limit {
				page = append(page, utxoPageCoinJSON(c))
			}
			total++
			koinu += c.koinu
		}
		out["coins"] = page
		out["total"] = total
		out["amount"] = float64(koinu) / 1e8
	}
	return out
}

func registerWalletUtxoPageRoute(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate) {
	mux.HandleFunc("/api/wallet/utxos/page", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if !requireWalletRead(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if cfg.ActiveWallet() == nil {
			writeJSON(w, http.StatusOK, map[string]interface{}{"total": 0, "coins": []interface{}{}, "groups": []interface{}{}, "keys": []interface{}{}})
			return
		}
		writeJSON(w, http.StatusOK, walletUtxoPage(cfg, r))
	})
}
