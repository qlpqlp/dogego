// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"

	"dogego/ui/websecurity"
	"dogego/wallet"
	"dogego/wallet/twofa"
)

func attachWallet2FAStatus(out map[string]any, w *wallet.Disk) {
	if out == nil || w == nil || !w.IsEncrypted() {
		return
	}
	g, err := w.TwoFactor()
	if err != nil {
		out["twofa_error"] = err.Error()
		return
	}
	st := g.Status()
	out["twofa_enabled"] = st.Enabled
	if st.Enabled {
		out["twofa_send_threshold"] = float64(st.SendThresholdKoinu) / 1e8
	}
}

func dogeToKoinu(v float64) int64 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) || v > 1e11 {
		return 0
	}
	return int64(math.Round(v * 1e8))
}

func wallet2FAStatusJSON(g *twofa.Guard) map[string]any {
	st := g.Status()
	out := map[string]any{
		"enabled":        st.Enabled,
		"enroll_pending": st.EnrollPending,
	}
	if st.Enabled {
		out["send_threshold"] = float64(st.SendThresholdKoinu) / 1e8
		out["recovery_codes_left"] = st.RecoveryCodesLeft
	}
	if st.SendApprovedUntil > 0 {
		out["send_approved_until"] = st.SendApprovedUntil
	}
	if st.LockedOutUntil > 0 {
		out["locked_out_until"] = st.LockedOutUntil
	}
	return out
}

func wallet2FAWriteErr(w http.ResponseWriter, status int, err error) {
	w.WriteHeader(status)
	out := map[string]any{"error": err.Error()}
	if errors.Is(err, twofa.ErrLockedOut) {
		out["twofa_locked_out"] = true
	}
	_ = json.NewEncoder(w).Encode(out)
}

// walletSend2FAGate enforces the send threshold for /api/wallet/send; false means a response was written.
func walletSend2FAGate(w http.ResponseWriter, cfg StartConfig, amountDOGE float64, otp string) bool {
	disk := cfg.ActiveWallet()
	if disk == nil || !disk.IsEncrypted() {
		return true
	}
	g, err := disk.TwoFactor()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(walletSendErrorResponse(-4, "wallet 2FA state unreadable: "+err.Error(), cfg))
		return false
	}
	if g.SendAllowed(dogeToKoinu(amountDOGE)) {
		return true
	}
	resp := map[string]any{}
	if strings.TrimSpace(otp) == "" {
		resp = walletSendErrorResponse(-13, "2FA code required for transactions above the wallet 2FA amount", cfg)
	} else if _, err := g.ApproveSend(otp); err != nil {
		resp = walletSendErrorResponse(-13, err.Error(), cfg)
		if errors.Is(err, twofa.ErrLockedOut) {
			resp["twofa_locked_out"] = true
		}
	} else {
		return true
	}
	resp["twofa_required"] = true
	resp["twofa_send_threshold"] = float64(g.SendThresholdKoinu()) / 1e8
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(resp)
	return false
}

func registerWallet2FARoutes(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate, live *LiveFeed) {
	// guard runs the shared checks; needUnlocked also requires an unlocked encrypted wallet.
	guard := func(w http.ResponseWriter, r *http.Request, post, needUnlocked bool) *twofa.Guard {
		if webGate != nil && !webGate.RequireUnlocked(w, r) {
			return nil
		}
		if post && r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return nil
		}
		if !post && r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return nil
		}
		if !isLoopback(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return nil
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		disk := cfg.ActiveWallet()
		if disk == nil {
			wallet2FAWriteErr(w, http.StatusBadRequest, errors.New("wallet disabled"))
			return nil
		}
		if !disk.IsEncrypted() {
			wallet2FAWriteErr(w, http.StatusBadRequest, errors.New("encrypt the wallet before enabling 2FA"))
			return nil
		}
		if needUnlocked && !disk.IsUnlocked() {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "unlock the wallet first", "wallet_locked": true})
			return nil
		}
		g, err := disk.TwoFactor()
		if err != nil {
			wallet2FAWriteErr(w, http.StatusInternalServerError, err)
			return nil
		}
		return g
	}
	type reqBody struct {
		Code          string   `json:"code"`
		SendThreshold *float64 `json:"send_threshold"`
	}
	decode := func(w http.ResponseWriter, r *http.Request) (reqBody, bool) {
		var b reqBody
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			wallet2FAWriteErr(w, http.StatusBadRequest, errors.New("invalid JSON"))
			return b, false
		}
		return b, true
	}
	patch := func() {
		if live != nil {
			live.PatchWalletEncryptionStatus(cfg.ActiveWallet())
		}
	}

	mux.HandleFunc("/api/wallet/2fa", func(w http.ResponseWriter, r *http.Request) {
		g := guard(w, r, false, false)
		if g == nil {
			return
		}
		_ = json.NewEncoder(w).Encode(wallet2FAStatusJSON(g))
	})

	mux.HandleFunc("/api/wallet/2fa/begin", func(w http.ResponseWriter, r *http.Request) {
		g := guard(w, r, true, true)
		if g == nil {
			return
		}
		account := strings.TrimSpace(cfg.Network)
		if account == "" {
			account = "mainnet"
		}
		secret, uri, err := g.BeginEnroll("DogeGo", account+" wallet")
		if err != nil {
			wallet2FAWriteErr(w, http.StatusBadRequest, err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"secret":         secret,
			"otpauth_uri":    uri,
			"send_threshold": float64(twofa.DefaultSendThresholdKoinu) / 1e8,
		})
	})

	mux.HandleFunc("/api/wallet/2fa/confirm", func(w http.ResponseWriter, r *http.Request) {
		g := guard(w, r, true, true)
		if g == nil {
			return
		}
		b, ok := decode(w, r)
		if !ok {
			return
		}
		var koinu int64
		if b.SendThreshold != nil {
			if koinu = dogeToKoinu(*b.SendThreshold); koinu <= 0 {
				wallet2FAWriteErr(w, http.StatusBadRequest, errors.New("send threshold must be a positive DOGE amount"))
				return
			}
		}
		codes, err := g.ConfirmEnroll(b.Code, koinu)
		if err != nil {
			wallet2FAWriteErr(w, http.StatusBadRequest, err)
			return
		}
		patch()
		out := wallet2FAStatusJSON(g)
		out["recovery_codes"] = codes
		_ = json.NewEncoder(w).Encode(out)
	})

	mux.HandleFunc("/api/wallet/2fa/threshold", func(w http.ResponseWriter, r *http.Request) {
		g := guard(w, r, true, false)
		if g == nil {
			return
		}
		b, ok := decode(w, r)
		if !ok {
			return
		}
		if b.SendThreshold == nil || dogeToKoinu(*b.SendThreshold) <= 0 {
			wallet2FAWriteErr(w, http.StatusBadRequest, errors.New("send threshold must be a positive DOGE amount"))
			return
		}
		if err := g.SetSendThreshold(b.Code, dogeToKoinu(*b.SendThreshold)); err != nil {
			wallet2FAWriteErr(w, http.StatusBadRequest, err)
			return
		}
		patch()
		_ = json.NewEncoder(w).Encode(wallet2FAStatusJSON(g))
	})

	mux.HandleFunc("/api/wallet/2fa/disable", func(w http.ResponseWriter, r *http.Request) {
		g := guard(w, r, true, true)
		if g == nil {
			return
		}
		b, ok := decode(w, r)
		if !ok {
			return
		}
		if err := g.Disable(b.Code); err != nil {
			wallet2FAWriteErr(w, http.StatusBadRequest, err)
			return
		}
		patch()
		_ = json.NewEncoder(w).Encode(wallet2FAStatusJSON(g))
	})
}
