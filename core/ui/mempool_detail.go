// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"dogego/config"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/store"
	"dogego/wire"
)

func koinuPerKBToDOGE(k uint64) float64 {
	if k == 0 {
		return 0
	}
	return float64(k) / 1e8
}

func mempoolDetailView(pool *mempool.Pool, utxo *store.UtxoCache, txIndex *store.TxIndex, blocks *store.RawBlockStore) consensus.PrevOutView {
	if utxo != nil {
		return consensus.AdmissionPrevOutViewWithUtxo(pool, utxo, txIndex, blocks)
	}
	return consensus.AdmissionPrevOutView(pool, txIndex, blocks)
}

func mempoolDetailFeeratePercentiles(pool *mempool.Pool, view consensus.PrevOutView) []float64 {
	out := []float64{0, 0, 0, 0, 0}
	if pool == nil || view == nil {
		return out
	}
	rates, weights := consensus.CollectMempoolFeerateSamples(pool.RawBlobs(), view)
	p := consensus.FeeratePercentilesKoinuPerKB(rates, weights)
	for i, k := range p {
		out[i] = float64(k) / 1e8
	}
	return out
}

func mempoolDetailFeesForTxID(pool *mempool.Pool, view consensus.PrevOutView, txid string) map[string]any {
	fees := map[string]any{
		"base":       0.0,
		"modified":   0.0,
		"ancestor":   0.0,
		"descendant": 0.0,
	}
	if pool == nil || view == nil || txid == "" {
		return fees
	}
	raw, err := pool.GetRawByTxID(txid)
	if err != nil {
		return fees
	}
	tx, err := wire.DeserializeTx(raw)
	if err != nil || tx == nil {
		return fees
	}
	report, err := consensus.PackageFeeReportForTx(tx, pool, view)
	if err != nil {
		return fees
	}
	base := float64(report.BaseFeeKoinu) / 1e8
	fees["base"] = base
	fees["modified"] = base
	fees["ancestor"] = float64(report.AncestorFeeKoinu) / 1e8
	fees["descendant"] = float64(report.DescendantFeeKoinu) / 1e8
	return fees
}

// MempoolDetailForAPI returns a Core getmempoolinfo-shaped subset plus a capped list of txs (verbose rows).
func MempoolDetailForAPI(pool *mempool.Pool, limit int, conf config.File, orphanCount func() int) map[string]any {
	return MempoolDetailForAPIWithStore(pool, limit, conf, orphanCount, nil, nil, nil, nil, 0, nil)
}

// MempoolDetailForAPIWithStore fills fees and feerate_percentiles when prevouts resolve.
// peerFeeFilterKoinuPerKB is the max BIP133 feefilter from connected peers (0 if none).
func MempoolDetailForAPIWithStore(pool *mempool.Pool, limit int, conf config.File, orphanCount func() int, orphanTxIDs func() []string, txIndex *store.TxIndex, blocks *store.RawBlockStore, utxo *store.UtxoCache, peerFeeFilterKoinuPerKB uint64, orphanSizes func() map[string]int) map[string]any {
	if pool == nil {
		return map[string]any{
			"loaded":      false,
			"dogego_note": "Mempool not available in this process",
		}
	}
	if limit <= 0 || limit > 500 {
		limit = 120
	}
	entries, err := pool.SortedMemPoolVerbose()
	if err != nil {
		return map[string]any{"loaded": true, "error": err.Error()}
	}
	n := len(entries)
	if n > limit {
		entries = entries[:limit]
	}
	// Live dashboard / RPC count must not resolve prevouts. That walk takes the
	// UTXO lock and froze getmempoolinfo.size and the WebUI mempool counter.
	_ = utxo
	_ = txIndex
	_ = blocks
	rows := make([]map[string]any, 0, len(entries))
	zeroFees := map[string]any{"base": 0.0, "modified": 0.0, "ancestor": 0.0, "descendant": 0.0}
	for _, e := range entries {
		rows = append(rows, map[string]any{
			"txid":    e.TxID,
			"size":    e.Size,
			"vsize":   e.VSize,
			"depends": e.Depends,
			"fees":    zeroFees,
		})
	}
	var orphanRows []map[string]any
	if orphanTxIDs != nil {
		seen := make(map[string]struct{}, len(rows))
		for _, r := range rows {
			if id, ok := r["txid"].(string); ok {
				seen[id] = struct{}{}
			}
		}
		var sizes map[string]int
		if orphanSizes != nil {
			sizes = orphanSizes()
		}
		for _, id := range orphanTxIDs() {
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			row := map[string]any{
				"txid":   id,
				"orphan": true,
			}
			if sz := sizes[id]; sz > 0 {
				row["size"] = sz
				row["vsize"] = sz
			}
			orphanRows = append(orphanRows, row)
			if len(orphanRows) >= limit {
				break
			}
		}
	}
	minCfg := conf.MinRelayTxFeeKoinuPerKB
	if minCfg == 0 {
		minCfg = uint64(consensus.DefaultMinRelayTxFeePerKB)
	}
	incrCfg := conf.IncrementalRelayFeeKoinuPerKB
	if incrCfg == 0 {
		incrCfg = pool.IncrementalRelayFeePerKB()
	}
	rolling := pool.MinRelayFeePerKB()
	configuredMin := uint64(consensus.MinRelayTxFeePerKB())
	effectiveMin := consensus.EffectiveMinRelayFeePerKB(0, rolling)
	if effectiveMin < configuredMin {
		effectiveMin = configuredMin
	}
	maxMem := pool.MaxMempoolLimitBytes()
	maxOrphan := conf.MaxOrphanTx
	if maxOrphan <= 0 {
		maxOrphan = 100
	}
	totalFee := 0.0
	oc := 0
	if orphanCount != nil {
		oc = orphanCount()
	}
	if oc == 0 && orphanTxIDs != nil {
		if ids := orphanTxIDs(); len(ids) > 0 {
			oc = len(ids)
		}
	}
	out := map[string]any{
		"loaded":                              true,
		"paused":                              pool.Paused(),
		"size":                                pool.Count(),
		"bytes":                               pool.TotalBytes(),
		"usage":                               pool.TotalBytes(),
		"maxmempool":                          maxMem,
		"dogego_max_transactions":             pool.MaxEntries(),
		"dogego_max_orphan_tx":                maxOrphan,
		"dogego_orphan_tx_count":              oc,
		"mempoolminfee":                       koinuPerKBToDOGE(effectiveMin),
		"minrelaytxfee":                       koinuPerKBToDOGE(configuredMin),
		"mempoolexpiry":                       pool.ExpiryHours(),
		"incrementalrelayfee":                 koinuPerKBToDOGE(incrCfg),
		"fullrbf":                             conf.MempoolFullRBF,
		"mempool_sequence":                    int64(pool.ChangeSequence()),
		"total_fee":                           totalFee,
		"transactions":                        rows,
		"transactions_total":                  n,
		"transactions_returned":               len(rows),
		"orphan_transactions":                 orphanRows,
		"orphan_transactions_total":           oc,
		"dogego_config_minrelay_koinu":        minCfg,
		"dogego_config_incremental_koinu":     incrCfg,
		"dogego_mempool_rolling_minfee_koinu": rolling,
		"dogego_peer_feefilter_max_koinu":     peerFeeFilterKoinuPerKB,
		"dogego_peer_feefilter_max":           koinuPerKBToDOGE(peerFeeFilterKoinuPerKB),
		"feerate_percentiles":                 []float64{0, 0, 0, 0, 0},
	}
	if oc > 0 && pool.Count() == 0 {
		out["dogego_sync_note"] = "Local mempool has no accepted transactions yet; peers have relayed transactions whose parents are not yet known to this node."
	}
	limits := consensus.MempoolRelayLimitsFromConfig(
		conf.MaxTxFeeKoinu,
		conf.LimitAncestorCount,
		conf.LimitDescendantCount,
		conf.LimitAncestorSizeKB,
		conf.LimitDescendantSizeKB,
	)
	out["package_policy"] = consensus.MempoolPackagePolicyMap(limits)
	sp := standardPolicyFromFile(conf)
	out["standard_policy"] = consensus.StandardPolicyMap(sp)
	out["permitbaremultisig"] = sp.AllowBareMultisig
	maxCarrier := sp.MaxDatacarrierBytes
	if maxCarrier <= 0 {
		maxCarrier = consensus.MaxDatacarrierBytes
	}
	out["maxdatacarriersize"] = maxCarrier
	switch {
	case rolling > 0 && rolling > minCfg:
		out["dogego_note"] = "mempoolminfee uses max(configured min, mempool rolling floor after eviction). Peer feefilter only affects what we announce to that peer."
	default:
		out["dogego_note"] = "Relay fees from dogecoinconf.json. Peer BIP133 feefilter is per-link (shown separately) and does not raise this node's admission floor."
	}
	if totalFee == 0 && pool.Count() > 0 {
		out["dogego_total_fee_note"] = "total_fee sums per-tx fees when prevouts resolve; may be 0 if prevouts are missing"
	}
	return out
}

func peerFeeFilterMaxKoinu(cfg StartConfig) uint64 {
	if cfg.PeerFeeFilterMax == nil {
		return 0
	}
	return cfg.PeerFeeFilterMax()
}
