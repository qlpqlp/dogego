// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dogego/chain"
	"dogego/consensus"
	"dogego/store"
	"dogego/wallet"
)

// walletScriptIndex maps wallet spend scripts to display addresses (all HD receive/change indices).
type walletScriptIndex struct {
	byScript map[string]string
}

func walletScriptIndexFor(cfg StartConfig) (walletScriptIndex, bool) {
	pub, scriptHash, err := chainVersions(cfg.Network)
	if err != nil {
		return walletScriptIndex{}, false
	}
	idx := walletScriptIndex{byScript: make(map[string]string)}
	if cfg.ActiveWallet() != nil {
		for _, script := range cfg.ActiveWallet().SpendScripts() {
			if len(script) == 0 {
				continue
			}
			if a := chain.ScriptPubKeyAddress(script, pub, scriptHash); a != "" {
				idx.byScript[string(script)] = a
			}
		}
	}
	if len(idx.byScript) == 0 && cfg.ActiveWallet() != nil {
		addr := strings.TrimSpace(walletAddr(cfg.ActiveWallet()))
		if addr != "" {
			if _, payload, err := chain.Base58CheckDecode(addr); err == nil {
				spk := chain.P2PKHScriptFromPubKeyHash(payload)
				idx.byScript[string(spk)] = addr
			}
		}
	}
	if len(idx.byScript) == 0 {
		return walletScriptIndex{}, false
	}
	return idx, true
}

func familySpendLockedSet(cfg StartConfig) map[string]struct{} {
	out := map[string]struct{}{}
	w := cfg.ActiveWallet()
	if w == nil {
		return out
	}
	for _, addr := range w.FamilySpendLockedAddresses() {
		if addr != "" {
			out[addr] = struct{}{}
		}
	}
	return out
}

func (idx walletScriptIndex) match(pkScript []byte) (addr string, ok bool) {
	if len(pkScript) == 0 {
		return "", false
	}
	a, ok := idx.byScript[string(pkScript)]
	return a, ok
}

// walletUtxoRowsCache memoises the wallet's UTXO rows. Collecting them streams the
// whole chainstate (tens of millions of coins, tens of seconds on mainnet) with
// the UtxoCache read lock held over the working set. The dashboard asks for the
// balance from /api/wallet, /api/summary and the send/history helpers every few
// seconds; without this cache a dozen scans overlapped, block connect queued
// behind their read locks, and the node main loop (which drives header catch-up)
// stalled behind connect - the tip fell minutes behind the network.
//
// Rules: at most one scan in flight (single-flight); callers within walletUtxoRowsTTL
// of the last scan get the snapshot; a stale snapshot is served immediately while a
// background scan refreshes it; only the very first call blocks on the scan.
type walletUtxoRowsCache struct {
	mu       sync.Mutex
	key      string
	rows     []walletUtxoTxRow
	tip      int64
	maturity int64
	ok       bool
	at       time.Time
	scanning bool
	done     chan struct{}
}

var walletUtxoRows walletUtxoRowsCache

// walletUtxoRowsTTL bounds how long a balance may lag chainActive; one scan per
// window regardless of how many dashboard calls arrive. <= 0 disables the cache
// (unit tests mutate the UTXO set between calls).
var walletUtxoRowsTTL = 20 * time.Second

func walletUtxoRowsCacheKey(cfg StartConfig, idx walletScriptIndex) string {
	// Wallet pointer + spend-script count: a new wallet, a fresh receive address
	// or a key import changes the set and must not be served from the old snapshot.
	return fmt.Sprintf("%p:%d:%s", cfg.ActiveWallet(), len(idx.byScript), cfg.Network)
}

// utxoConnectLagForWallet is stored bodies ahead of chainActive. The dashboard
// balance path must not walk the chainstate while that gap is large.
func utxoConnectLagForWallet(cfg StartConfig) int64 {
	if cfg.SyncSnapshot == nil {
		return 0
	}
	s := cfg.SyncSnapshot()
	if s.ContiguousRaw < 0 || s.ChainActive < 0 {
		return 0
	}
	lag := s.ContiguousRaw - s.ChainActive
	if lag < 0 {
		return 0
	}
	return lag
}

func collectWalletUtxoRowsFromCache(cfg StartConfig) (rows []walletUtxoTxRow, tip, maturity int64, ok bool) {
	utxo := utxoCacheLive(cfg)
	// Same source as RPC listunspent. Do this before requiring a live UTXO tip or
	// script index: falling through to getwalletinfo was walking all of chainstate
	// and hanging /api/wallet while listunspent already had the spendable coin.
	if w := cfg.ActiveWallet(); w != nil && w.HasOwnedCoins() {
		idx, _ := walletScriptIndexFor(cfg)
		return scanWalletUtxoRowsFromOwned(cfg, utxo, idx, w)
	}
	if utxo == nil || utxo.TipHeight() < 0 {
		return nil, 0, 0, false
	}
	idx, okIdx := walletScriptIndexFor(cfg)
	if !okIdx {
		return nil, 0, 0, false
	}
	scan := func() (rows []walletUtxoTxRow, tip, maturity int64, ok bool) {
		if w := cfg.ActiveWallet(); w != nil {
			if scanned := w.ListScannedTx(); len(scanned) > 0 {
				return scanWalletUtxoRowsFromScanned(cfg, utxo, idx, scanned)
			}
			// History scan already ran and matched nothing: the wallet is empty
			// (Core reads balance from wallet txs, never the UTXO set). Walking all
			// of chainstate here every 20 s also evicted the block cache connect
			// depends on.
			if w.MaxScannedBlockHeight() >= 0 {
				tip := utxo.TipHeight()
				return []walletUtxoTxRow{}, tip, int64(coinbaseMaturityBlocks(cfg.Network, tip)), true
			}
		}
		// No wallet index yet: only the full script filter, and only when connect is close.
		// A history scan rebuilds the index; walking all of chainstate meanwhile held
		// every wallet request for many minutes.
		if utxoConnectLagForWallet(cfg) > 512 || walletHistoryScanning(cfg) {
			return nil, utxo.TipHeight(), 0, false
		}
		return scanWalletUtxoRows(cfg, utxo, idx)
	}
	if walletUtxoRowsTTL <= 0 {
		return scan()
	}
	key := walletUtxoRowsCacheKey(cfg, idx)
	c := &walletUtxoRows
	c.mu.Lock()
	fresh := c.ok && c.key == key && time.Since(c.at) < walletUtxoRowsTTL
	if fresh {
		rows, tip, maturity, ok = c.rows, c.tip, c.maturity, c.ok
		c.mu.Unlock()
		return rows, tip, maturity, ok
	}
	haveStale := c.ok && c.key == key
	if c.scanning {
		if haveStale {
			rows, tip, maturity, ok = c.rows, c.tip, c.maturity, true
			c.mu.Unlock()
			return rows, tip, maturity, ok
		}
		// First snapshot not ready: wait for the in-flight scan instead of starting another.
		done := c.done
		c.mu.Unlock()
		<-done
		c.mu.Lock()
		rows, tip, maturity, ok = c.rows, c.tip, c.maturity, c.ok && c.key == key
		c.mu.Unlock()
		return rows, tip, maturity, ok
	}
	c.scanning = true
	c.done = make(chan struct{})
	done := c.done
	c.mu.Unlock()
	if haveStale {
		go func() {
			r, t, m, okScan := scan()
			c.store(key, r, t, m, okScan, done)
		}()
		c.mu.Lock()
		rows, tip, maturity, ok = c.rows, c.tip, c.maturity, true
		c.mu.Unlock()
		return rows, tip, maturity, ok
	}
	rows, tip, maturity, ok = scan()
	c.store(key, rows, tip, maturity, ok, done)
	return rows, tip, maturity, ok
}

func (c *walletUtxoRowsCache) store(key string, rows []walletUtxoTxRow, tip, maturity int64, ok bool, done chan struct{}) {
	c.mu.Lock()
	c.key, c.rows, c.tip, c.maturity, c.ok = key, rows, tip, maturity, ok
	c.at = time.Now()
	c.scanning = false
	c.mu.Unlock()
	close(done)
}

// InvalidateWalletUtxoRows drops the dashboard balance snapshot after a wallet
// spend is applied outside the normal connect path.
func InvalidateWalletUtxoRows() {
	invalidateWalletUtxoRows()
}

// invalidateWalletUtxoRows drops the snapshot so the next balance call rescans
// (wallet reload, rescan finished, chainstate reset).
func invalidateWalletUtxoRows() {
	c := &walletUtxoRows
	c.mu.Lock()
	c.ok = false
	c.key = ""
	c.at = time.Time{}
	c.mu.Unlock()
	invalidateWalletUtxoPage()
}

func scanWalletUtxoRows(cfg StartConfig, utxo *store.UtxoCache, idx walletScriptIndex) (rows []walletUtxoTxRow, tip, maturity int64, ok bool) {
	scriptSet := make(map[string]struct{}, len(idx.byScript))
	for script := range idx.byScript {
		scriptSet[script] = struct{}{}
	}
	tip = utxo.TipHeight()
	maturity = int64(coinbaseMaturityBlocks(cfg.Network, tip))
	rows = make([]walletUtxoTxRow, 0, 64)
	for _, row := range utxo.FilterRowsByScriptSet(scriptSet, 0) {
		addr, match := idx.match(row.PkScript)
		if !match {
			continue
		}
		conf := int64(1)
		if tip >= 0 && row.Height >= 0 {
			conf = tip - row.Height + 1
			if conf < 1 {
				conf = 1
			}
		}
		rows = append(rows, walletUtxoTxRow{
			txid: row.TxID, vout: row.Vout, height: row.Height,
			valueKoinu: row.Value, confirmations: conf, address: addr,
			coinbase: row.Coinbase,
		})
	}
	return rows, tip, maturity, true
}

// scanWalletUtxoRowsFromOwned mirrors RPC listunspent's WalletOwnedUtxos path.
func scanWalletUtxoRowsFromOwned(cfg StartConfig, utxo *store.UtxoCache, idx walletScriptIndex, w *wallet.Disk) (rows []walletUtxoTxRow, tip, maturity int64, ok bool) {
	if w == nil {
		return nil, 0, 0, false
	}
	tip = int64(-1)
	if utxo != nil {
		tip = utxo.TipHeight()
	}
	maturity = int64(coinbaseMaturityBlocks(cfg.Network, tip))
	pkhVer, shVer, verErr := chainVersions(cfg.Network)
	owned := w.OwnedUTXORows()
	rows = make([]walletUtxoTxRow, 0, len(owned))
	for _, row := range owned {
		if tip >= 0 && row.Height > tip {
			continue
		}
		// Tracked scripts are wider than the spend-script index (watch, imported,
		// adopted change). Name the coin by its own script: an empty address
		// falls back to the primary receive address and its HD path downstream.
		addr := ""
		if a, match := idx.match(row.PkScript); match {
			addr = a
		} else if verErr == nil {
			addr = chain.ScriptPubKeyAddress(row.PkScript, pkhVer, shVer)
		}
		conf := int64(1)
		if tip >= 0 && row.Height >= 0 {
			conf = tip - row.Height + 1
			if conf < 1 {
				conf = 1
			}
		}
		rows = append(rows, walletUtxoTxRow{
			txid: row.TxID, vout: row.Vout, height: row.Height,
			valueKoinu: row.Value, confirmations: conf, address: addr,
			coinbase: row.Coinbase,
		})
	}
	return rows, tip, maturity, true
}

// scanWalletUtxoRowsFromScanned resolves each scanned receive with one chainstate
// Get. That is enough for spendable balance once history scan and ConnectBlock
// have both passed the coin's height.
func scanWalletUtxoRowsFromScanned(cfg StartConfig, utxo *store.UtxoCache, idx walletScriptIndex, scanned []wallet.ScannedTx) (rows []walletUtxoTxRow, tip, maturity int64, ok bool) {
	if utxo == nil {
		return nil, 0, 0, false
	}
	tip = utxo.TipHeight()
	maturity = int64(coinbaseMaturityBlocks(cfg.Network, tip))
	if tip < 0 {
		return nil, tip, maturity, true
	}
	rows = make([]walletUtxoTxRow, 0, 16)
	seen := make(map[string]struct{}, len(scanned))
	for _, tx := range scanned {
		if tx.Category != "receive" || tx.AmountKoinu <= 0 {
			continue
		}
		if tx.BlockHeight > tip {
			continue
		}
		key := fmt.Sprintf("%s:%d", tx.TxID, tx.Vout)
		if _, dup := seen[key]; dup {
			continue
		}
		e, found := utxo.Lookup(tx.TxID, tx.Vout)
		if !found {
			continue
		}
		seen[key] = struct{}{}
		addr, match := idx.match(e.PkScript)
		if !match {
			addr = strings.TrimSpace(tx.Address)
		}
		if addr == "" {
			if pkhVer, shVer, err := chainVersions(cfg.Network); err == nil {
				addr = chain.ScriptPubKeyAddress(e.PkScript, pkhVer, shVer)
			}
		}
		h := e.Height
		if h < 0 {
			h = tx.BlockHeight
		}
		conf := tip - h + 1
		if conf < 1 {
			conf = 1
		}
		rows = append(rows, walletUtxoTxRow{
			txid: tx.TxID, vout: tx.Vout, height: h,
			valueKoinu: e.Value, confirmations: conf, address: addr,
			coinbase: e.Coinbase,
		})
	}
	return rows, tip, maturity, true
}

// walletBalanceFromUtxoCache sums confirmed and immature balances from the in-memory UTXO
// set (same source BlockStep uses). Avoids slow getwalletinfo/listunspent on solo miners.
func walletBalanceFromUtxoCache(cfg StartConfig) (confirmed, immature float64, utxoCount int, ok bool) {
	rows, _, maturity, ok := collectWalletUtxoRowsFromCache(cfg)
	if !ok {
		return 0, 0, 0, false
	}
	if len(rows) == 0 {
		return 0, 0, 0, true
	}
	lockedFamily := familySpendLockedSet(cfg)
	mem := walletMempoolEffect(cfg)
	var confKoinu, immKoinu int64
	for _, r := range rows {
		if _, held := lockedFamily[r.address]; held {
			continue
		}
		if _, spent := mem.spent[walletSpendKey(r.txid, r.vout)]; spent {
			continue
		}
		if r.coinbase && r.confirmations > 0 && r.confirmations < maturity {
			immKoinu += r.valueKoinu
		} else if r.confirmations > 0 {
			confKoinu += r.valueKoinu
		}
		utxoCount++
	}
	// Core's spendable balance drops coins a mempool tx already spends and adds
	// our own change (spendzeroconfchange). The change is not a second copy of
	// the coin that paid for the send.
	confKoinu += mem.changeKoinu
	utxoCount += mem.changeCount
	return float64(confKoinu) / 1e8, float64(immKoinu) / 1e8, utxoCount, true
}

// walletScannedPendingBalance sums receive transactions the block scan found
// above the live UTXO tip. Those coins are not spendable until ConnectBlock
// reaches them. A receive at or below the tip that is absent from the UTXO
// set was spent, and an unknown tip must not turn that history into pending.
func walletScannedPendingBalance(cfg StartConfig) (float64, int) {
	w := cfg.ActiveWallet()
	if w == nil {
		return 0, 0
	}
	scanned := w.ListScannedTx()
	if len(scanned) == 0 {
		return 0, 0
	}
	utxo := utxoCacheLive(cfg)
	chainTip := int64(-1)
	if utxo != nil {
		chainTip = utxo.TipHeight()
	}
	cachedUTXOs := make(map[string]struct{})
	if rows, _, _, ok := collectWalletUtxoRowsFromCache(cfg); ok {
		for _, r := range rows {
			cachedUTXOs[fmt.Sprintf("%s:%d", r.txid, r.vout)] = struct{}{}
		}
	}
	var pendingKoinu int64
	pendingCount := 0
	for _, tx := range scanned {
		if tx.Category != "receive" || tx.AmountKoinu <= 0 {
			continue
		}
		key := fmt.Sprintf("%s:%d", tx.TxID, tx.Vout)
		if _, inUTXO := cachedUTXOs[key]; inUTXO {
			continue
		}
		// TipHeight is -1 while the UTXO cache is resetting, and -1 is below
		// every real block. Counting those receives made the already-spent
		// 1 DOGE show as pending next to the change that replaced it.
		// Only a receive strictly above a known tip is still waiting to connect.
		if chainTip < 0 || tx.BlockHeight <= chainTip {
			continue
		}
		if utxo != nil {
			if _, found := utxo.Lookup(tx.TxID, tx.Vout); found {
				continue
			}
		}
		pendingKoinu += tx.AmountKoinu
		pendingCount++
	}
	return float64(pendingKoinu) / 1e8, pendingCount
}

// walletListUnspentFromUtxoCache returns listunspent-shaped rows for Send coin control (fast solo-miner path).
func walletListUnspentFromUtxoCache(cfg StartConfig) ([]interface{}, bool) {
	rows, _, maturity, ok := collectWalletUtxoRowsFromCache(cfg)
	if !ok {
		return nil, false
	}
	if len(rows) == 0 {
		return []interface{}{}, true
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].height != rows[j].height {
			return rows[i].height > rows[j].height
		}
		return rows[i].txid > rows[j].txid
	})
	lockedFamily := familySpendLockedSet(cfg)
	mem := walletMempoolEffect(cfg)
	out := make([]interface{}, 0, len(rows))
	for _, r := range rows {
		if _, spent := mem.spent[walletSpendKey(r.txid, r.vout)]; spent {
			continue
		}
		spendable := true
		if r.coinbase && r.confirmations > 0 && r.confirmations < maturity {
			spendable = false
		}
		if r.confirmations < 1 {
			spendable = false
		}
		if _, held := lockedFamily[r.address]; held {
			spendable = false
		}
		addr := r.address
		if addr == "" {
			addr = walletAddr(cfg.ActiveWallet())
		}
		out = append(out, map[string]interface{}{
			"txid":          r.txid,
			"vout":          r.vout,
			"address":       addr,
			"amount":        float64(r.valueKoinu) / 1e8,
			"confirmations": r.confirmations,
			"spendable":     spendable,
			"solvable":      spendable,
			"safe":          spendable,
		})
	}
	return out, true
}

type walletUtxoTxRow struct {
	txid          string
	vout          uint32
	height        int64
	valueKoinu    int64
	confirmations int64
	address       string
	coinbase      bool
}

// walletTxPageFromUtxoCache lists wallet receive rows from the UTXO cache (fast solo-miner path).
func walletTxPageFromUtxoCache(cfg StartConfig, offset, limit int, q, kind string) (total int, items []interface{}, ok bool) {
	rows, tip, maturity, ok := collectWalletUtxoRowsFromCache(cfg)
	if !ok {
		return 0, nil, false
	}
	var pending []wallet.ScannedTx
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "all", "received", "receive":
		pending = walletMempoolHistoryRows(cfg, "received", q)
	}
	if len(rows) == 0 && len(pending) == 0 {
		return 0, []interface{}{}, true
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].height != rows[j].height {
			return rows[i].height > rows[j].height
		}
		return rows[i].txid > rows[j].txid
	})
	filtered := filterWalletUtxoRows(rows, q, kind, maturity)
	entries := make([]map[string]interface{}, 0, len(pending)+len(filtered))
	for _, r := range pending {
		entries = append(entries, scannedTxToUIEntry(cfg, r, tip, kind))
	}
	for _, r := range filtered {
		addr := r.address
		if addr == "" {
			addr = walletAddr(cfg.ActiveWallet())
		}
		entries = append(entries, walletUtxoRowToEntryWithPQ(cfg, r, addr, maturity, cfg.ActiveJournal()))
	}
	entries = walletCollapseUIEntries(entries)
	total = len(entries)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 {
		end = offset + limit
		if end > total {
			end = total
		}
	}
	items = make([]interface{}, end-offset)
	for i, e := range entries[offset:end] {
		items[i] = e
	}
	return total, items, true
}

// walletTxHistoryUsesScannedSendFastPath reports whether /api/wallet/txs may list sends from wallet.db scan index.
func walletTxHistoryUsesScannedSendFastPath(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "sent", "send", "quantum":
		return true
	default:
		return false
	}
}

// walletTxPageFromScannedSend lists confirmed wallet sends from wallet.db (no UTXO-cache walk).
func walletTxPageFromScannedSend(cfg StartConfig, offset, limit int, q, kind string) (total int, items []interface{}, ok bool) {
	if cfg.ActiveWallet() == nil {
		return 0, nil, false
	}
	scanned := cfg.ActiveWallet().ListScannedTx()
	if len(scanned) == 0 {
		return 0, nil, false
	}
	tip := int64(-1)
	if utxo := utxoCacheLive(cfg); utxo != nil {
		tip = utxo.TipHeight()
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	q = strings.ToLower(strings.TrimSpace(q))
	filtered := make([]wallet.ScannedTx, 0, len(scanned))
	for _, r := range scanned {
		if r.Category != "send" {
			continue
		}
		if q != "" {
			blob := strings.ToLower(strings.Join([]string{
				r.TxID, r.Address, "send", "sent",
				fmt.Sprint(float64(r.AmountKoinu) / 1e8),
			}, " "))
			if !strings.Contains(blob, q) {
				continue
			}
		}
		entry := scannedSendToUIEntry(cfg, r, tip, kind)
		if !walletHistoryEntryMatchesKind(entry, kind) {
			continue
		}
		filtered = append(filtered, r)
	}
	filtered = append(filtered, walletMempoolHistoryRows(cfg, "sent", q)...)
	sort.Slice(filtered, func(i, j int) bool {
		hi, hj := walletHistoryHeightKey(filtered[i].BlockHeight), walletHistoryHeightKey(filtered[j].BlockHeight)
		if hi != hj {
			return hi > hj
		}
		return filtered[i].TxID > filtered[j].TxID
	})
	total = len(filtered)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 {
		end = offset + limit
		if end > total {
			end = total
		}
	}
	pageRows := filtered[offset:end]
	entries := make([]map[string]interface{}, 0, len(pageRows))
	for _, r := range pageRows {
		entry := scannedSendToUIEntry(cfg, r, tip, kind)
		entries = append(entries, entry)
	}
	items = make([]interface{}, len(entries))
	for i := range entries {
		items[i] = entries[i]
	}
	return total, items, true
}

func scannedSendToUIEntry(cfg StartConfig, r wallet.ScannedTx, tip int64, kind ...string) map[string]interface{} {
	return scannedTxToUIEntry(cfg, r, tip, kind...)
}

func scannedTxToUIEntry(cfg StartConfig, r wallet.ScannedTx, tip int64, kind ...string) map[string]interface{} {
	category := strings.TrimSpace(r.Category)
	if category == "" {
		category = "receive"
	}
	conf := int64(0)
	if r.BlockHeight < 0 {
		conf = 0
	} else if tip >= 0 && r.BlockHeight >= 0 {
		conf = tip - r.BlockHeight + 1
		if conf < 1 {
			conf = 1
		}
	} else {
		conf = 1
	}
	rowTime := r.BlockHeight
	if cfg.ActiveJournal() != nil && r.BlockHeight >= 0 {
		if h80, err := cfg.ActiveJournal().ReadHeaderAt(r.BlockHeight); err == nil {
			rowTime = headerTimeUnix(h80)
		}
	}
	txKind := "received"
	if category == "send" {
		txKind = "sent"
	}
	amountKoinu := r.AmountKoinu
	if category == "send" && amountKoinu > 0 {
		amountKoinu = -amountKoinu
	}
	entry := map[string]interface{}{
		"account":            "",
		"label":              "",
		"address":            r.Address,
		"category":           category,
		"amount":             float64(amountKoinu) / 1e8,
		"confirmations":      conf,
		"txid":               r.TxID,
		"time":               rowTime,
		"timereceived":       rowTime,
		"bip125-replaceable": "no",
		"walletconflicts":    []interface{}{},
		"tx_kind":            txKind,
		"vout":               r.Vout,
		"trusted":            conf > 0,
	}
	if r.BlockHeight >= 0 {
		entry["blockheight"] = r.BlockHeight
		entry["blockindex"] = r.Vout
		if cfg.ActiveJournal() != nil {
			if h80, err := cfg.ActiveJournal().ReadHeaderAt(r.BlockHeight); err == nil {
				entry["blocktime"] = headerTimeUnix(h80)
			}
		}
	}
	if r.FeeKoinu > 0 {
		entry["fee"] = float64(r.FeeKoinu) / 1e8
	}
	// Prefer wallet.db hex. When it is missing (older scans, tx_index_embed_tx
	// off), load from mempool / txindex / the block at this height so History
	// can tag QUANTUM the same way Blockstep does, then persist for next load.
	hx := walletTxHexCached(cfg, r.TxID)
	if hx == "" {
		hx = walletTxHexForUI(cfg, r.TxID, r.BlockHeight)
	}
	if hx != "" {
		entry["hex"] = hx
		kindFilter := ""
		if len(kind) > 0 {
			kindFilter = kind[0]
		}
		if category == "send" {
			walletRefreshSendEntryFromHex(cfg, entry, hx, kindFilter)
		} else {
			enrichWalletPQUIEntry(entry, hx)
		}
	}
	return entry
}

// scannedCategoryMatchesKind filters wallet.db rows before any hex lookup.
// Quantum still needs the cached hex, so every category is a candidate.
func scannedCategoryMatchesKind(category, kind string) bool {
	kind = strings.ToLower(strings.TrimSpace(kind))
	category = strings.ToLower(strings.TrimSpace(category))
	switch kind {
	case "", "all", "quantum":
		return true
	case "sent", "send":
		return category == "send"
	case "received", "receive":
		return category == "receive"
	case "mining", "mining_immature", "immature", "generate":
		return false
	default:
		return true
	}
}

// walletTxPageFromScannedHistory lists receive+send rows from wallet.db (no UTXO-cache walk).
func walletTxPageFromScannedHistory(cfg StartConfig, offset, limit int, q, kind string) (total int, items []interface{}, ok bool) {
	if cfg.ActiveWallet() == nil {
		return 0, nil, false
	}
	scanned := wallet.DropChangeReceives(cfg.ActiveWallet().ListScannedTx())
	// A wallet's first payment has no confirmed row yet; it is still listed while it sits in the mempool.
	if len(scanned) == 0 && !walletHasMempoolRows(cfg) {
		return 0, nil, false
	}
	tip := int64(-1)
	if utxo := utxoCacheLive(cfg); utxo != nil {
		tip = utxo.TipHeight()
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	q = strings.ToLower(strings.TrimSpace(q))
	filtered := make([]wallet.ScannedTx, 0, len(scanned))
	for _, r := range scanned {
		if !scannedCategoryMatchesKind(r.Category, kind) {
			continue
		}
		if kind == "quantum" || q != "" {
			entry := scannedTxToUIEntry(cfg, r, tip, kind)
			if !walletHistoryEntryMatchesKind(entry, kind) {
				continue
			}
			if q != "" && !walletHistoryEntryMatchesSearch(entry, q) {
				continue
			}
		}
		filtered = append(filtered, r)
	}
	filtered = wallet.DropChangeReceives(append(filtered, walletMempoolHistoryRows(cfg, kind, q)...))
	sort.Slice(filtered, func(i, j int) bool {
		hi, hj := walletHistoryHeightKey(filtered[i].BlockHeight), walletHistoryHeightKey(filtered[j].BlockHeight)
		if hi != hj {
			return hi > hj
		}
		return filtered[i].TxID > filtered[j].TxID
	})
	total = len(filtered)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 {
		end = offset + limit
		if end > total {
			end = total
		}
	}
	pageRows := filtered[offset:end]
	entries := make([]map[string]interface{}, 0, len(pageRows))
	for _, r := range pageRows {
		entries = append(entries, scannedTxToUIEntry(cfg, r, tip, kind))
	}
	entries = walletCollapseUIEntries(entries)
	items = make([]interface{}, len(entries))
	for i := range entries {
		items[i] = entries[i]
	}
	return total, items, true
}

func walletScanHasReceiveRows(w *wallet.Disk) bool {
	if w == nil {
		return false
	}
	for _, r := range w.ListScannedTx() {
		if r.Category == "receive" {
			return true
		}
	}
	return false
}

func walletHistoryEntryMatchesSearch(entry map[string]interface{}, q string) bool {
	if entry == nil || q == "" {
		return true
	}
	q = strings.ToLower(strings.TrimSpace(q))
	blob := strings.ToLower(strings.Join([]string{
		strFromAny(entry["txid"]),
		strFromAny(entry["address"]),
		strFromAny(entry["category"]),
		strFromAny(entry["tx_kind"]),
		fmt.Sprint(entry["amount"]),
	}, " "))
	return strings.Contains(blob, q)
}

// walletTxHistoryUsesUtxoFastPath reports whether /api/wallet/txs may use the UTXO-cache
// fast path. That path only lists receive/mining rows (no sends, no PQ enrichment).
func walletTxHistoryUsesUtxoFastPath(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "all", "received", "mining", "mining_immature", "immature", "generate":
		return true
	default:
		return false
	}
}

func walletUtxoRowMatchesKind(kindVal, filter string) bool {
	switch filter {
	case "sent":
		return kindVal == "sent" || kindVal == "send" || kindVal == "sent_pq"
	case "received":
		return kindVal == "received" || kindVal == "receive" || kindVal == "received_pq"
	case "mining":
		return kindVal == "mining" || kindVal == "mining_immature" || kindVal == "generate" || kindVal == "immature"
	case "quantum":
		return kindVal == "sent_pq" || kindVal == "received_pq"
	}
	return true
}

func filterWalletUtxoRows(rows []walletUtxoTxRow, q, kind string, maturity int64) []walletUtxoTxRow {
	q = strings.ToLower(strings.TrimSpace(q))
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = "all"
	}
	out := make([]walletUtxoTxRow, 0, len(rows))
	for _, r := range rows {
		kindVal := walletUtxoTxKind(r, maturity)
		if kind != "all" && !walletUtxoRowMatchesKind(kindVal, kind) {
			continue
		}
		if q != "" {
			blob := strings.ToLower(strings.Join([]string{
				r.txid, kindVal, fmt.Sprint(float64(r.valueKoinu) / 1e8),
			}, " "))
			if !strings.Contains(blob, q) {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func walletUtxoTxKind(r walletUtxoTxRow, maturity int64) string {
	if r.coinbase && r.confirmations > 0 {
		if maturity > 0 && r.confirmations < maturity {
			return "mining_immature"
		}
		return "mining"
	}
	return "received"
}

func walletUtxoRowToEntry(r walletUtxoTxRow, address string, maturity int64, j *store.HeaderJournal) map[string]interface{} {
	kind := walletUtxoTxKind(r, maturity)
	rowTime := r.height
	if j != nil && r.height >= 0 {
		if h80, err := j.ReadHeaderAt(r.height); err == nil {
			rowTime = headerTimeUnix(h80)
		}
	}
	entry := map[string]interface{}{
		"account":            "",
		"label":              "",
		"address":            address,
		"category":           "receive",
		"amount":             float64(r.valueKoinu) / 1e8,
		"confirmations":      r.confirmations,
		"txid":               r.txid,
		"time":               rowTime,
		"timereceived":       rowTime,
		"bip125-replaceable": "no",
		"walletconflicts":    []interface{}{},
		"tx_kind":            kind,
		"vout":               r.vout,
		"trusted":            r.confirmations > 0,
	}
	if r.height >= 0 {
		entry["blockheight"] = r.height
		entry["blockindex"] = r.vout
		if j != nil {
			if h80, err := j.ReadHeaderAt(r.height); err == nil {
				entry["blocktime"] = headerTimeUnix(h80)
			}
		}
	}
	return entry
}

func walletUtxoRowToEntryWithPQ(cfg StartConfig, r walletUtxoTxRow, address string, maturity int64, j *store.HeaderJournal) map[string]interface{} {
	entry := walletUtxoRowToEntry(r, address, maturity, j)
	enrichWalletReceiveUIEntry(cfg, entry)
	return entry
}

func walletHasScannedIndex(w *wallet.Disk) bool {
	return w != nil && len(w.ListScannedTx()) > 0
}

func walletHasMempoolRows(cfg StartConfig) bool {
	return len(walletMempoolEffect(cfg).rows) > 0
}

// walletHistoryFromScan reports whether wallet.db history plus mempool rows is the
// complete list. A wallet that owns no coin yet has nothing else to show, so its
// pending first receive must not fall through to the chainstate-only lists.
func walletHistoryFromScan(cfg StartConfig) bool {
	w := cfg.ActiveWallet()
	if walletHasScannedIndex(w) {
		return true
	}
	return w != nil && !w.HasOwnedCoins() && walletHasMempoolRows(cfg)
}

// walletTxPageMergedAll combines wallet.db history when indexed, else UTXO receives + scan sends.
func walletTxPageMergedAll(cfg StartConfig, offset, limit int, q string) (total int, items []interface{}, ok bool) {
	if cfg.ActiveWallet() == nil || !walletHasScannedIndex(cfg.ActiveWallet()) {
		return 0, nil, false
	}
	if walletScanHasReceiveRows(cfg.ActiveWallet()) {
		return walletTxPageFromScannedHistory(cfg, offset, limit, q, "all")
	}
	_, recvItems, recvOK := walletTxPageFromUtxoCache(cfg, 0, 0, q, "all")
	if !recvOK {
		return 0, nil, false
	}
	_, sendItems, sendOK := walletTxPageFromScannedSend(cfg, 0, 0, q, "all")
	if !sendOK {
		return 0, nil, false
	}
	merged := append(sendItems, recvItems...)
	mergedMaps := make([]map[string]interface{}, 0, len(merged))
	for _, item := range merged {
		if m, ok := item.(map[string]interface{}); ok && m != nil {
			mergedMaps = append(mergedMaps, m)
		}
	}
	mergedMaps = walletCollapseUIEntries(mergedMaps)
	sort.Slice(mergedMaps, func(i, j int) bool {
		return walletHistoryEntrySortKey(mergedMaps[i]) > walletHistoryEntrySortKey(mergedMaps[j])
	})
	total = len(mergedMaps)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 {
		end = offset + limit
		if end > total {
			end = total
		}
	}
	page := mergedMaps[offset:end]
	items = make([]interface{}, len(page))
	for i, e := range page {
		items[i] = e
	}
	return total, items, true
}

func walletHistoryEntrySortKey(item interface{}) int64 {
	m, ok := item.(map[string]interface{})
	if !ok || m == nil {
		return 0
	}
	if h, ok := historyEntryInt64(m["blockheight"]); ok {
		return h<<32 + historyEntryInt64Or(m["vout"], 0)
	}
	if t, ok := historyEntryInt64(m["time"]); ok {
		return t
	}
	return 0
}

func historyEntryInt64(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func historyEntryInt64Or(v interface{}, def int64) int64 {
	if n, ok := historyEntryInt64(v); ok {
		return n
	}
	return def
}

// walletCollapseUIEntries dedupes UI history rows: one send per txid, one receive per txid+address.
func walletCollapseUIEntries(entries []map[string]interface{}) []map[string]interface{} {
	if len(entries) <= 1 {
		return entries
	}
	sendByTx := make(map[string]int)
	recvByKey := make(map[string]int)
	out := make([]map[string]interface{}, 0, len(entries))
	for _, e := range entries {
		if e == nil {
			continue
		}
		cat, _ := e["category"].(string)
		txid, _ := e["txid"].(string)
		addr, _ := e["address"].(string)
		switch cat {
		case "send":
			id := strings.ToLower(strings.TrimSpace(txid))
			if id == "" {
				out = append(out, e)
				continue
			}
			amt := historyEntryAmountKoinu(e)
			if i, ok := sendByTx[id]; ok {
				if absHistoryKoinu(amt) > absHistoryKoinu(historyEntryAmountKoinu(out[i])) {
					out[i] = e
				}
				continue
			}
			sendByTx[id] = len(out)
			out = append(out, e)
		case "receive":
			key := strings.ToLower(strings.TrimSpace(txid)) + ":" + strings.TrimSpace(addr)
			if i, ok := recvByKey[key]; ok {
				out[i]["amount"] = historyEntryFloat(out[i]["amount"]) + historyEntryFloat(e["amount"])
				bhNew, _ := historyEntryInt64(e["blockheight"])
				bhOld, _ := historyEntryInt64(out[i]["blockheight"])
				if bhNew > bhOld {
					out[i]["blockheight"] = e["blockheight"]
					out[i]["confirmations"] = e["confirmations"]
					out[i]["vout"] = e["vout"]
					out[i]["time"] = e["time"]
				}
				continue
			}
			recvByKey[key] = len(out)
			out = append(out, e)
		default:
			out = append(out, e)
		}
	}
	if len(sendByTx) > 0 {
		kept := make([]map[string]interface{}, 0, len(out))
		for _, e := range out {
			cat, _ := e["category"].(string)
			if strings.EqualFold(cat, "receive") {
				id := strings.ToLower(strings.TrimSpace(strFromAny(e["txid"])))
				if _, ok := sendByTx[id]; ok {
					continue
				}
			}
			kept = append(kept, e)
		}
		out = kept
	}
	sort.Slice(out, func(i, j int) bool {
		return walletHistoryEntrySortKey(out[i]) > walletHistoryEntrySortKey(out[j])
	})
	return out
}

func historyEntryFloat(v interface{}) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	default:
		return 0
	}
}

func historyEntryAmountKoinu(e map[string]interface{}) int64 {
	return int64(historyEntryFloat(e["amount"]) * 1e8)
}

func absHistoryKoinu(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func utxoCacheLive(cfg StartConfig) *store.UtxoCache {
	if cfg.UtxoCache == nil {
		return nil
	}
	return cfg.UtxoCache()
}

func chainVersions(network string) (pubkeyVer, scriptHashVer byte, err error) {
	net, err := networkFromUISlug(network)
	if err != nil {
		return 0, 0, err
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return 0, 0, err
	}
	return p.PubkeyHashAddrID, p.ScriptHashAddrID, nil
}

func coinbaseMaturityBlocks(network string, height int64) int {
	net, err := networkFromUISlug(network)
	if err != nil {
		return 30
	}
	if height < 0 {
		height = 0
	}
	return consensus.LookupConsensus(net, height).CoinbaseMaturity
}

type walletUtxoMeta struct {
	Kind         string
	Label        string
	FamilyID     string
	Path         string
	FamilyLocked bool
}

// annotateWalletUtxoRows names the wallet that owns each coin and marks family
// and outpoint locks. Locked coins stay in the list so they can be unlocked.
func annotateWalletUtxoRows(cfg StartConfig, rows []interface{}) []interface{} {
	if len(rows) == 0 {
		return rows
	}
	an := newWalletUtxoAnnotator(cfg)
	for _, item := range rows {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		addr, _ := m["address"].(string)
		addr = strings.TrimSpace(addr)
		info := an.info(addr)
		m["wallet_kind"] = info.Kind
		m["wallet_label"] = info.Label
		if info.FamilyID != "" {
			m["family_id"] = info.FamilyID
		}
		if info.Path != "" {
			m["wallet_path"] = info.Path
		}
		m["family_locked"] = info.FamilyLocked
		txid, _ := m["txid"].(string)
		held := an.outpointLocked(txid, utxoVoutNum(m["vout"]))
		m["outpoint_locked"] = held
		if info.FamilyLocked || held {
			m["spendable"] = false
			m["solvable"] = false
		}
	}
	return rows
}

// walletUtxoAnnotator names the wallet that owns an address and knows which
// outpoints are locked. Build it once per listing; info caches per address.
type walletUtxoAnnotator struct {
	disk     *wallet.Disk
	primary  string
	meta     map[string]walletUtxoMeta
	locked   map[string]struct{}
	hdPath   map[string]string
	imported map[string]bool
	cache    map[string]walletUtxoMeta
}

func newWalletUtxoAnnotator(cfg StartConfig) *walletUtxoAnnotator {
	disk := cfg.ActiveWallet()
	an := &walletUtxoAnnotator{
		disk:   disk,
		meta:   map[string]walletUtxoMeta{},
		locked: map[string]struct{}{},
		cache:  map[string]walletUtxoMeta{},
	}
	if disk != nil {
		an.primary = strings.TrimSpace(disk.Address())
		for _, m := range disk.ListFamilyMembers() {
			addr := strings.TrimSpace(m.Address)
			if addr == "" {
				continue
			}
			label := strings.TrimSpace(m.Name)
			if label == "" {
				label = "Family"
			}
			an.meta[addr] = walletUtxoMeta{
				Kind: "family", Label: label, FamilyID: m.ID, Path: m.Path,
				FamilyLocked: !m.SpendUnlocked,
			}
		}
		for _, o := range disk.ListLockedOutpoints() {
			an.locked[o.TxID+":"+strconv.FormatUint(uint64(o.Vout), 10)] = struct{}{}
		}
	}
	an.hdPath, an.imported = walletHDPathByAddress(cfg, disk)
	return an
}

func (an *walletUtxoAnnotator) info(addr string) walletUtxoMeta {
	if info, ok := an.cache[addr]; ok {
		return info
	}
	info, known := an.meta[addr]
	if !known {
		label := ""
		if an.disk != nil && addr != "" {
			label = strings.TrimSpace(an.disk.Label(addr))
		}
		switch {
		case label != "":
			info = walletUtxoMeta{Kind: "labeled", Label: label}
		case addr != "" && addr == an.primary:
			info = walletUtxoMeta{Kind: "receive", Label: "This wallet"}
		case an.imported[addr]:
			info = walletUtxoMeta{Kind: "imported", Label: "Imported wallet"}
		default:
			info = walletUtxoMeta{Kind: "wallet", Label: "Wallet"}
		}
	}
	if info.Path == "" && addr != "" {
		info.Path = an.hdPath[addr]
	}
	an.cache[addr] = info
	return info
}

func (an *walletUtxoAnnotator) outpointLocked(txid string, vout uint32) bool {
	txid = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(txid, "0x")))
	_, held := an.locked[txid+":"+strconv.FormatUint(uint64(vout), 10)]
	return held
}

// walletHDPathByAddress maps each issued HD address to its BIP44 path, and
// reports which addresses come from an imported key tree. An imported tree
// reuses the same paths as the wallet's own seed (both have an m/44'/3'/0'/0/0),
// so the path alone does not say which wallet owns a coin.
// ListAddressEntries keeps those paths when the spend seed is sealed.
func walletHDPathByAddress(cfg StartConfig, disk *wallet.Disk) (paths map[string]string, imported map[string]bool) {
	paths = map[string]string{}
	imported = map[string]bool{}
	if disk == nil {
		return paths, imported
	}
	pkh, sh, err := chainVersions(cfg.Network)
	if err != nil {
		return paths, imported
	}
	for _, e := range disk.ListAddressEntries(pkh, sh) {
		addr := strings.TrimSpace(e.Address)
		if addr == "" {
			continue
		}
		if e.IsImported {
			imported[addr] = true
		}
		path := strings.TrimSpace(e.HDPath)
		if path == "" {
			continue
		}
		if _, ok := paths[addr]; !ok {
			paths[addr] = path
		}
	}
	return paths, imported
}

func utxoVoutNum(v interface{}) uint32 {
	switch n := v.(type) {
	case uint32:
		return n
	case uint64:
		return uint32(n)
	case int:
		if n < 0 {
			return 0
		}
		return uint32(n)
	case int64:
		if n < 0 {
			return 0
		}
		return uint32(n)
	case float64:
		if n < 0 {
			return 0
		}
		return uint32(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil || i < 0 {
			return 0
		}
		return uint32(i)
	default:
		return 0
	}
}
