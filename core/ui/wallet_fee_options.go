// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"dogego/consensus"
	"dogego/ui/websecurity"
)

const (
	// walletFeeMaxKoinuPerKB caps the Send fee picker and /api/wallet/send fee_rate
	// at 100x Core RECOMMENDED_MIN_TX_FEE (1 DOGE/kB).
	walletFeeMaxKoinuPerKB uint64 = uint64(consensus.RecommendedMinTxFee) * 100
	// walletFeeTypicalTxBytes sizes the fee preview for a one-input, two-output P2PKH send.
	walletFeeTypicalTxBytes = 250
)

// walletFeeFixedDOGE is the miner fee each Send preset always uses.
// These are fixed amounts, not estimatesmartfee quotes.
var walletFeeFixedDOGE = []struct {
	id   string
	doge float64
}{
	{id: "slow", doge: 0.001},
	{id: "normal", doge: 0.01},
	{id: "fast", doge: 0.1},
}

// walletFeePolicy is the fee range the wallet will create transactions in, in koinu per kB.
type walletFeePolicy struct {
	minRelay    uint64 // effective node min relay (configured, rolling mempool minimum)
	incremental uint64 // Core incrementalrelayfee, used as the slider step
	walletMin   uint64 // network minimum relay fee; Slow is a fixed 0.001 DOGE
	max         uint64
}

func walletFeePolicyFor(cfg StartConfig) walletFeePolicy {
	minRelay := consensus.MinRelayTxFeePerKB()
	if v := cfg.EffectiveFile.MinRelayTxFeeKoinuPerKB; v > minRelay {
		minRelay = v
	}
	incr := uint64(consensus.DefaultIncrementalRelayFeePerKB)
	if cfg.Pool != nil {
		if v := cfg.Pool.MinRelayFeePerKB(); v > minRelay {
			minRelay = v
		}
		if v := cfg.Pool.IncrementalRelayFeePerKB(); v > 0 {
			incr = v
		}
	}
	// Send may use the network minimum (0.001 DOGE/kB on mainnet). The Slow preset
	// is a fixed 0.001 DOGE miner fee, which is below the old 0.01 DOGE/kB wallet floor.
	walletMin := minRelay
	max := walletFeeMaxKoinuPerKB
	if walletMin*10 > max {
		max = walletMin * 10
	}
	return walletFeePolicy{minRelay: minRelay, incremental: incr, walletMin: walletMin, max: max}
}

// snap rounds rate up to the incremental relay step and clamps it into [walletMin, max].
func (p walletFeePolicy) snap(rate uint64) uint64 {
	if p.incremental > 0 && rate%p.incremental != 0 {
		rate = (rate/p.incremental + 1) * p.incremental
	}
	if rate < p.walletMin {
		rate = p.walletMin
	}
	if rate > p.max {
		rate = p.max
	}
	return rate
}

// checkSendRate validates a per-send fee rate (DOGE/kB) against the wallet fee policy.
func (p walletFeePolicy) checkSendRate(rateDOGE float64) string {
	if math.IsNaN(rateDOGE) || math.IsInf(rateDOGE, 0) || rateDOGE <= 0 {
		return "fee_rate must be a positive number (DOGE/kB)"
	}
	koinu := uint64(math.Round(rateDOGE * 1e8))
	if koinu < p.walletMin {
		return fmt.Sprintf("Fee rate %s DOGE/kB is below the wallet minimum of %s DOGE/kB (Core mintxfee / min relay fee).",
			feeRateText(koinu), feeRateText(p.walletMin))
	}
	if koinu > p.max {
		return fmt.Sprintf("Fee rate %s DOGE/kB is above the wallet maximum of %s DOGE/kB.",
			feeRateText(koinu), feeRateText(p.max))
	}
	return ""
}

func feeRateText(koinu uint64) string {
	return strconv.FormatFloat(float64(koinu)/1e8, 'f', -1, 64)
}

// rateForFixedFeeKoinu is the DOGE/kB rate that charges targetKoinu on a transaction of nBytes.
func rateForFixedFeeKoinu(targetKoinu uint64, nBytes int) uint64 {
	if nBytes <= 0 {
		return targetKoinu
	}
	return (targetKoinu*1000 + uint64(nBytes) - 1) / uint64(nBytes)
}

// walletFeeOptions builds Slow / Normal / Fast as fixed miner fees, plus the custom slider range.
func walletFeeOptions(cfg StartConfig) map[string]interface{} {
	p := walletFeePolicyFor(cfg)
	tiers := make([]map[string]interface{}, 0, len(walletFeeFixedDOGE))
	var prev uint64
	for _, spec := range walletFeeFixedDOGE {
		want := uint64(math.Round(spec.doge * 1e8))
		rate := p.snap(rateForFixedFeeKoinu(want, walletFeeTypicalTxBytes))
		if rate < prev {
			rate = prev
		}
		prev = rate
		paid := float64(consensus.FeeForSize(rate, walletFeeTypicalTxBytes)) / 1e8
		show := spec.doge
		if paid > spec.doge+1e-8 {
			show = paid
		}
		tiers = append(tiers, map[string]interface{}{
			"id":                 spec.id,
			"fee_doge":           show,
			"fee_rate":           float64(rate) / 1e8,
			"estimated_fee_doge": paid,
			"fixed":              true,
		})
	}
	out := map[string]interface{}{
		"tiers":              tiers,
		"default_tier":       "normal",
		"min_fee_rate":       float64(p.walletMin) / 1e8,
		"max_fee_rate":       float64(p.max) / 1e8,
		"step_fee_rate":      float64(p.incremental) / 1e8,
		"min_relay_fee_rate": float64(p.minRelay) / 1e8,
		"recommended_min":    float64(consensus.RecommendedMinTxFee) / 1e8,
		"typical_tx_bytes":   walletFeeTypicalTxBytes,
		"market_data":        false,
		"fixed_fees":         true,
		"block_seconds":      60,
	}
	if w := cfg.ActiveWallet(); w != nil {
		if fee := w.PayTxFee(); fee > 0 {
			out["wallet_fee_rate"] = fee
		}
	}
	return out
}

// walletFeeTierRate returns the preset rate for id (koinu/kB), 0 when unknown.
func walletFeeTierRate(cfg StartConfig, id string) uint64 {
	opts := walletFeeOptions(cfg)
	tiers, _ := opts["tiers"].([]map[string]interface{})
	for _, t := range tiers {
		if t["id"] == id {
			if r, ok := t["fee_rate"].(float64); ok {
				return uint64(math.Round(r * 1e8))
			}
		}
	}
	return 0
}

func registerWalletFeeOptionsRoute(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate) {
	mux.HandleFunc("/api/wallet/fee-options", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(walletFeeOptions(cfg))
	})
}
