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
	"strings"

	"dogego/consensus"
	"dogego/rpc"
	"dogego/ui/websecurity"
	"dogego/wallet"
)

// walletSendErrorResponse shapes Send-tab errors with optional fee guidance (Core-shaped codes).
func walletSendErrorResponse(code int, msg string, cfg StartConfig) map[string]interface{} {
	return walletSendErrorResponseRate(code, msg, cfg, 0)
}

// walletFeeRejectReason reports whether a mempool reject is one a higher fee rate fixes.
func walletFeeRejectReason(msg string) bool {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "absurdly-high-fee") || strings.Contains(lower, "max fee") {
		return false
	}
	return strings.Contains(lower, "min fee not met") ||
		strings.Contains(lower, "min relay fee") ||
		strings.Contains(lower, "minimum relay fee") ||
		strings.Contains(lower, "rate limited free transaction") ||
		strings.Contains(lower, "insufficient fee") ||
		strings.Contains(lower, "insufficient priority") ||
		strings.Contains(lower, "fee is below")
}

// walletSendErrorResponseRate is walletSendErrorResponse with the fee rate the failed
// send used (DOGE/kB, 0 = wallet default), so a raise hint always suggests more.
func walletSendErrorResponseRate(code int, msg string, cfg StartConfig, attemptedRate float64) map[string]interface{} {
	out := map[string]interface{}{
		"error": msg,
		"code":  code,
	}
	if code == -6 {
		if strings.Contains(strings.ToLower(msg), "post-quantum") || strings.Contains(strings.ToLower(msg), "pq carrier") {
			out["fee_hint"] = msg
			return out
		}
		if confirmed, immature, _, ok := walletBalanceFromUtxoCache(cfg); ok && immature > 0 && confirmed < 1e-8 {
			hint := fmt.Sprintf(
				"Mining rewards are not spendable yet (coinbase maturity ~240 blocks on testnet). Spendable: %.4f DOGE; immature: %.4f DOGE. Raising the fee rate will not help until coinbases mature.",
				confirmed, immature,
			)
			out["fee_hint"] = hint
			out["immature_only"] = true
			return out
		}
		out["fee_hint"] = "Not enough spendable DOGE for the amount plus the network fee. Lower the amount, use Max, or pick a slower fee."
		return out
	}
	if !walletFeeRejectReason(msg) {
		return out
	}
	out["reject_reason"] = msg
	p := walletFeePolicyFor(cfg)
	if attemptedRate <= 0 {
		attemptedRate = walletSuggestedFeeRateDOGE(cfg)
	}
	attempted := uint64(math.Round(attemptedRate * 1e8))
	next := attempted * 2
	if fast := walletFeeTierRate(cfg, "fast"); fast > next {
		next = fast
	}
	next = p.snap(next)
	if next <= attempted {
		out["fee_hint"] = fmt.Sprintf("Rejected by network policy (%s). The fee rate is already at the wallet maximum of %s DOGE/kB.", msg, feeRateText(p.max))
		return out
	}
	rate := float64(next) / 1e8
	est := estimateWalletSendFeeDOGE(rate)
	out["suggested_fee_rate"] = rate
	out["estimated_fee_doge"] = est
	hint := fmt.Sprintf("Rejected by network policy (%s). Raise the fee rate to about %s DOGE/kB (~%.4f DOGE fee) and try again.", msg, feeRateText(next), est)
	if strings.Contains(strings.ToLower(msg), "insufficient fee") {
		hint = fmt.Sprintf("Another transaction in the mempool already spends these coins (%s). Wait for it to confirm, or replace it with a fee rate of about %s DOGE/kB (~%.4f DOGE fee).", msg, feeRateText(next), est)
	}
	out["fee_hint"] = hint
	return out
}

func registerWalletSendRoute(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate) {
	mux.HandleFunc("/api/wallet/send", func(w http.ResponseWriter, r *http.Request) {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if cfg.ActiveWallet() == nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "wallet disabled"})
			return
		}
		if cfg.WalletSend == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "wallet send is not available yet"})
			return
		}
		if msg := walletSendSyncBlock(cfg); msg != "" {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": msg,
				"code":  -28,
			})
			return
		}
		if locked, msg := walletFileLockedErr(cfg); locked {
			w.WriteHeader(http.StatusBadRequest)
			resp := walletSendErrorResponse(-13, msg, cfg)
			resp["wallet_locked"] = true
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		if err := cfg.ActiveWallet().RequireMainnetEncryption(cfg.Network); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(walletSendErrorResponse(-15, err.Error(), cfg))
			return
		}
		var body struct {
			Address               string                   `json:"address"`
			Amount                float64                  `json:"amount"`
			PQTag                 string                   `json:"pq_tag"`
			PQCommit              string                   `json:"pq_commitment"`
			PQMode                string                   `json:"pq_mode"`
			FeeRate               *float64                 `json:"fee_rate"`
			SubtractFeeFromAmount bool                     `json:"subtract_fee_from_amount"`
			Inputs                []map[string]interface{} `json:"inputs"`
			OTP                   string                   `json:"otp"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid JSON"})
			return
		}
		dest := strings.TrimSpace(body.Address)
		if dest == "" || body.Amount <= 0 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "address and positive amount required"})
			return
		}
		attemptedRate := 0.0
		if body.FeeRate != nil {
			if msg := walletFeePolicyFor(cfg).checkSendRate(*body.FeeRate); msg != "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": msg, "code": -8})
				return
			}
			attemptedRate = *body.FeeRate
		}
		if !walletSend2FAGate(w, cfg, body.Amount, body.OTP) {
			return
		}
		if strings.EqualFold(strings.TrimSpace(body.PQMode), "carrier") {
			if cfg.ActiveWallet() == nil || !cfg.ActiveWallet().PqCarrierEnabled() {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(walletSendErrorResponse(-8, "pq_carrier_enabled is false (enable under Settings → Wallet)", cfg))
				return
			}
			if cfg.RPCInvoke == nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "wallet send is not available yet"})
				return
			}
			addrJ, _ := json.Marshal(dest)
			amtJ, _ := json.Marshal(body.Amount)
			fundOpts := map[string]interface{}{"skip_pq_commitment": true}
			if tag := strings.TrimSpace(strings.ToUpper(body.PQTag)); tag != "" {
				fundOpts["pq_tag"] = tag
			}
			if body.FeeRate != nil && *body.FeeRate > 0 {
				fundOpts["fee_rate"] = *body.FeeRate
			}
			if body.SubtractFeeFromAmount {
				fundOpts["subtractFeeFromAmount"] = true
			}
			if len(body.Inputs) > 0 {
				fundOpts["inputs"] = body.Inputs
			}
			optsJ, _ := json.Marshal(fundOpts)
			res := cfg.RPCInvoke("dogego_sendpqcarrier", []json.RawMessage{addrJ, amtJ, optsJ})
			if errMsg, code := rpcResultErr(res); code != 0 {
				status := http.StatusBadRequest
				if code == -1 {
					status = http.StatusServiceUnavailable
				}
				w.WriteHeader(status)
				resp := walletSendErrorResponseRate(code, errMsg, cfg, attemptedRate)
				if code == -1 || strings.Contains(strings.ToLower(errMsg), "not available") {
					resp["retryable"] = true
				}
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			result, _ := res["result"].(map[string]interface{})
			resp := map[string]interface{}{
				"pq_mode": "carrier",
				"status":  "broadcasting",
			}
			if result != nil {
				if txc, _ := result["txc_txid"].(string); txc != "" {
					resp["txid"] = txc
					resp["txc_txid"] = txc
				}
				if txr, _ := result["txr_txid"].(string); txr != "" {
					resp["txr_txid"] = txr
				}
				if tag, _ := result["tag"].(string); tag != "" {
					resp["pq_tag"] = tag
				}
				if scheme, _ := result["scheme"].(string); scheme != "" {
					resp["pq_scheme"] = scheme
				}
				if commit, _ := result["commitment"].(string); commit != "" {
					resp["pq_commitment"] = commit
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		var fundOpts map[string]interface{}
		if strings.EqualFold(strings.TrimSpace(body.PQMode), "none") {
			// Per-send opt-out: no TX_C/TX_R carrier pair and no OP_RETURN commitment,
			// even when the wallet flags turn PQ on by default.
			fundOpts = map[string]interface{}{"skip_pq_commitment": true}
		} else if strings.TrimSpace(body.PQCommit) != "" {
			tag := strings.ToUpper(strings.TrimSpace(body.PQTag))
			if tag == "" {
				tag = "FLC1"
			}
			fundOpts = map[string]interface{}{
				"pqcommit": map[string]interface{}{
					"tag":        tag,
					"commitment": strings.TrimSpace(strings.TrimPrefix(strings.ToLower(body.PQCommit), "0x")),
				},
			}
		}
		if body.FeeRate != nil && *body.FeeRate > 0 {
			if fundOpts == nil {
				fundOpts = map[string]interface{}{}
			}
			fundOpts["fee_rate"] = *body.FeeRate
		}
		if body.SubtractFeeFromAmount {
			if fundOpts == nil {
				fundOpts = map[string]interface{}{}
			}
			fundOpts["subtractFeeFromAmount"] = true
		}
		if len(body.Inputs) > 0 {
			if fundOpts == nil {
				fundOpts = map[string]interface{}{}
			}
			fundOpts["inputs"] = body.Inputs
		}
		detail, code, msg := cfg.WalletSend.CallDetailed(dest, body.Amount, fundOpts)
		if code != 0 {
			status := http.StatusBadRequest
			if code == -1 {
				status = http.StatusServiceUnavailable
			}
			w.WriteHeader(status)
			resp := walletSendErrorResponseRate(code, msg, cfg, attemptedRate)
			if code == -1 || strings.Contains(strings.ToLower(msg), "not available") {
				resp["retryable"] = true
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		resp := map[string]interface{}{
			"txid":   detail.Txid,
			"status": detail.Status,
		}
		if detail.Hex != "" {
			resp["hex"] = detail.Hex
			enrichWalletSendUIEntry(resp, detail.Hex)
		}
		if detail.BroadcastError != "" {
			resp["broadcast_error"] = detail.BroadcastError
		}
		if detail.PQNote != "" {
			resp["pq_note"] = detail.PQNote
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
}

func walletSuggestedFeeRateDOGE(cfg StartConfig) float64 {
	if cfg.ActiveWallet() != nil {
		if fee := cfg.ActiveWallet().PayTxFee(); fee > 0 {
			return fee
		}
	}
	if cfg.RPCInvoke != nil {
		if res := cfg.RPCInvoke("estimatesmartfee", []json.RawMessage{json.RawMessage(`6`)}); res != nil {
			if result, ok := res["result"].(map[string]interface{}); ok {
				if rate, ok := result["feerate"].(float64); ok && rate > 0 {
					return rate
				}
			}
		}
	}
	return math.Max(float64(consensus.MinRelayTxFeePerKB())/1e8*2, wallet.DefaultPayTxFeeDOGE)
}

func estimateWalletSendFeeDOGE(feePerKb float64) float64 {
	if feePerKb <= 0 {
		feePerKb = 0.001
	}
	return math.Max(feePerKb*0.25, 0.0001)
}

// walletSendLiveTipSlack is how far the connected chain may trail the header tip
// while send stays available. Core's wallet spends confirmed coins it knows about
// in every sync state; the connected chain plus the mempool already say which of
// those coins are spent. Only initial block download (the same boundary the mempool
// uses) holds send, so a slow peer or a tip race of a few dozen blocks is fine.
const walletSendLiveTipSlack = rpc.WalletSpendTipSlackBlocks

// walletSendSyncBlock refuses a send only while the node is still in initial block
// download: the connected chain trails the header tip by more than
// walletSendLiveTipSlack. A missing body or a lagging index is a sync detail the
// wallet works through, the way Core keeps the wallet open while it catches up.
func walletSendSyncBlock(cfg StartConfig) string {
	if cfg.SyncSnapshot == nil {
		return ""
	}
	s := cfg.SyncSnapshot()
	if s.Headers < 0 {
		return ""
	}
	chainAt := s.ChainActive
	if chainAt < 0 {
		chainAt = s.ContiguousRaw
	}
	if chainAt >= 0 && s.Headers-chainAt > walletSendLiveTipSlack {
		return fmt.Sprintf("Initial block download in progress (chain at %d, headers at %d). Send opens once the chain is within %d blocks of the tip.", chainAt, s.Headers, walletSendLiveTipSlack)
	}
	return ""
}
