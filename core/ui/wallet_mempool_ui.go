// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"dogego/consensus"
	"dogego/mempool"
	"dogego/wallet"
	"dogego/wire"
)

// Core trusts unconfirmed change from the wallet's own sends (spendable) but not
// unconfirmed payments from others (unconfirmed_balance only). Mixing the two put
// an incoming mempool payment in Available and Pending at once.
type walletMempoolEffectResult struct {
	spent            map[string]struct{}
	changeKoinu      int64
	changeCount      int
	receiveKoinu     int64
	rows             []wallet.ScannedTx
	paidReceiveAddrs []string
}

var walletMempoolEffectCache struct {
	sync.Mutex
	at  time.Time
	key string
	res walletMempoolEffectResult
}

func walletMempoolEffect(cfg StartConfig) walletMempoolEffectResult {
	empty := walletMempoolEffectResult{spent: map[string]struct{}{}}
	if cfg.Pool == nil || cfg.Pool.Count() == 0 {
		return empty
	}
	key := fmt.Sprintf("%p:%d", cfg.ActiveWallet(), cfg.Pool.Count())
	walletMempoolEffectCache.Lock()
	if walletMempoolEffectCache.key == key && time.Since(walletMempoolEffectCache.at) < 2*time.Second && walletMempoolEffectCache.res.spent != nil {
		res := walletMempoolEffectCache.res
		walletMempoolEffectCache.Unlock()
		return res
	}
	walletMempoolEffectCache.Unlock()
	res := computeWalletMempoolEffect(cfg)
	walletMempoolEffectCache.Lock()
	walletMempoolEffectCache.key = key
	walletMempoolEffectCache.at = time.Now()
	walletMempoolEffectCache.res = res
	walletMempoolEffectCache.Unlock()
	return res
}

func walletMempoolReceiveDOGE(cfg StartConfig) float64 {
	return float64(walletMempoolEffect(cfg).receiveKoinu) / 1e8
}

// retireDetectedReceives advances the Receive address when a payment has landed
// on it. includeUTXO also checks confirmed coins in the chainstate cache, so a
// payment rotates before the history scan cursor reaches that block. Change
// from the wallet's own sends is not in the mempool receive rows.
func retireDetectedReceives(cfg StartConfig, includeUTXO bool) {
	w := cfg.ActiveWallet()
	if w == nil {
		return
	}
	var addrs []string
	effect := walletMempoolEffect(cfg)
	for _, r := range effect.rows {
		if r.Category == "receive" && r.AmountKoinu > 0 && strings.TrimSpace(r.Address) != "" {
			addrs = append(addrs, r.Address)
		}
	}
	addrs = append(addrs, effect.paidReceiveAddrs...)
	if includeUTXO {
		if rows, _, _, ok := collectWalletUtxoRowsFromCache(cfg); ok {
			for _, r := range rows {
				if r.valueKoinu > 0 && strings.TrimSpace(r.address) != "" {
					addrs = append(addrs, r.address)
				}
			}
		}
	}
	if len(addrs) == 0 {
		return
	}
	_ = w.RetirePaidReceiveAddresses(addrs)
}

func walletHistoryHeightKey(h int64) int64 {
	if h < 0 {
		return int64(^uint64(0) >> 1)
	}
	return h
}

func walletMempoolHistoryRows(cfg StartConfig, kind, q string) []wallet.ScannedTx {
	rows := walletMempoolEffect(cfg).rows
	if len(rows) == 0 {
		return nil
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]wallet.ScannedTx, 0, len(rows))
	for _, r := range rows {
		entry := scannedTxToUIEntry(cfg, r, -1, kind)
		if !walletHistoryEntryMatchesKind(entry, kind) {
			continue
		}
		if q != "" && !walletHistoryEntryMatchesSearch(entry, q) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func computeWalletMempoolEffect(cfg StartConfig) walletMempoolEffectResult {
	res := walletMempoolEffectResult{spent: map[string]struct{}{}}
	if cfg.Pool == nil {
		return res
	}
	idx, okIdx := walletScriptIndexFor(cfg)
	if !okIdx {
		return res
	}
	utxo := utxoCacheLive(cfg)
	entries, err := cfg.Pool.SortedTransactions()
	if err != nil || len(entries) == 0 {
		return res
	}
	tracked := make(map[string][]byte, len(idx.byScript))
	for script := range idx.byScript {
		tracked[script] = []byte(script)
	}
	for _, ent := range entries {
		tx, err := wire.DeserializeTx(ent.Raw)
		if err != nil || tx == nil {
			continue
		}
		var spentTotal int64
		sendAddr := ""
		recvByAddr := make(map[string]int64)
		for _, in := range tx.Vin {
			if consensus.IsNullOutpoint(&in) {
				continue
			}
			var value int64
			addr := ""
			txid := ""
			found := false
			if utxo != nil {
				if e, ok := utxo.LookupOutpoint(in.PrevHash, in.PrevIdx); ok {
					if a, mine := idx.match(e.PkScript); mine {
						found = true
						value = e.Value
						addr = a
						txid = mempool.TxIDDisplayHex(in.PrevHash)
					}
				}
			}
			// The owned index is what the Send balance lists. A chainstate miss
			// (or a script the public keypool does not match while locked) must
			// still drop that coin, or the change is added on top of it.
			if w := cfg.ActiveWallet(); w != nil {
				if c, ok := w.OwnedCoinByOutpoint(in.PrevHash, in.PrevIdx); ok {
					if !found {
						found = true
						value = c.Value
						addr = c.Address
					}
					if c.TxID != "" {
						txid = c.TxID
					}
				}
			}
			if !found {
				continue
			}
			if txid == "" {
				txid = mempool.TxIDDisplayHex(in.PrevHash)
			}
			res.spent[walletSpendKey(txid, in.PrevIdx)] = struct{}{}
			res.spent[walletSpendKey(mempool.TxIDDisplayHex(in.PrevHash), in.PrevIdx)] = struct{}{}
			spentTotal += value
			if sendAddr == "" {
				sendAddr = addr
			}
		}
		var recvRows []wallet.ScannedTx
		for i, out := range tx.Vout {
			addr, mine := idx.match(out.PkScript)
			if !mine || out.Value <= 0 {
				continue
			}
			recvByAddr[addr] += out.Value
			if spentTotal > 0 {
				res.changeKoinu += out.Value
				res.changeCount++
				// Paying this wallet's own receive QR is still a payment. Change
				// on the change chain must not retire the Receive address.
				if w := cfg.ActiveWallet(); w != nil && w.IsReceiveChainAddress(addr) {
					res.paidReceiveAddrs = append(res.paidReceiveAddrs, addr)
				}
			} else {
				res.receiveKoinu += out.Value
			}
			recvRows = append(recvRows, wallet.ScannedTx{
				TxID: ent.TxID, Category: "receive", Address: addr,
				AmountKoinu: out.Value, Vout: uint32(i), BlockHeight: -1,
			})
		}
		if spentTotal <= 0 {
			res.rows = append(res.rows, recvRows...)
			continue
		}
		dest := sendAddr
		if pkh, sh, err := chainVersions(cfg.Network); err == nil {
			if d := wallet.PaymentDestAddress(tx.Vout, tracked, pkh, sh); d != "" {
				dest = d
			}
		}
		res.rows = append(res.rows, wallet.ScannedTx{
			TxID: ent.TxID, Category: "send", Address: dest,
			AmountKoinu: -wallet.SendDisplayKoinu(spentTotal, recvByAddr, sendAddr, tx.Vout, tracked),
			BlockHeight: -1,
		})
		// recvRows on a spend are change; keep them off history / reports.
	}
	return res
}

func walletSpendKey(txid string, vout uint32) string {
	return strings.ToLower(strings.TrimSpace(txid)) + ":" + strconv.FormatUint(uint64(vout), 10)
}
