// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"dogego/chain"
	"dogego/ui/websecurity"
	"dogego/wallet"
)

func registerWalletToolRoutes(mux *http.ServeMux, cfg StartConfig, webGate *websecurity.Gate) {
	p, err := walletToolParams(cfg.Network)
	if err != nil {
		p, _ = chain.ParamsFor(chain.MainnetDogecoin)
	}
	mainnet := p.Net == chain.MainnetDogecoin

	mux.HandleFunc("/api/wallet/family", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, familyMemberViews(cfg, disk))
		case http.MethodPost:
			if !requireWalletToolWrite(w, r) {
				return
			}
			var body struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			m, err := disk.CreateFamilyMember(body.Name)
			if err != nil {
				writeWalletToolError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, m)
		case http.MethodDelete:
			if !requireWalletToolWrite(w, r) {
				return
			}
			if err := disk.RemoveFamilyMember(r.URL.Query().Get("id")); err != nil {
				writeWalletToolError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/wallet/family/spend", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		if r.Method != http.MethodPost || !requireWalletToolWrite(w, r) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		var body struct {
			ID       string `json:"id"`
			Unlocked bool   `json:"unlocked"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		m, err := disk.SetFamilySpendUnlocked(body.ID, body.Unlocked)
		if err != nil {
			writeWalletToolError(w, err)
			return
		}
		outs := disk.OwnedOutpointsForAddress(m.Address)
		if len(outs) > 0 {
			if err := disk.SetLockedOutpoints(body.Unlocked, outs); err != nil {
				writeWalletToolError(w, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "spend_locked": !m.SpendUnlocked})
	})

	mux.HandleFunc("/api/wallet/utxo/lock", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		if r.Method != http.MethodPost || !requireWalletToolWrite(w, r) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		var body struct {
			Unlock   bool          `json:"unlock"`
			TxID     string        `json:"txid"`
			Vout     uint32        `json:"vout"`
			Address  string        `json:"address"`
			FamilyID string        `json:"family_id"`
			Utxos    []utxoLockRef `json:"utxos"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		listed, err := lockedOutpointsFromBody(body.Utxos)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer invalidateWalletUtxoPage()
		if id := strings.TrimSpace(body.FamilyID); id != "" {
			m, err := disk.SetFamilySpendUnlocked(id, body.Unlock)
			if err != nil {
				writeWalletToolError(w, err)
				return
			}
			outs := listed
			if len(outs) == 0 {
				outs = disk.OwnedOutpointsForAddress(m.Address)
			}
			if len(outs) > 0 {
				if err := disk.SetLockedOutpoints(body.Unlock, outs); err != nil {
					writeWalletToolError(w, err)
					return
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "spend_locked": !m.SpendUnlocked, "count": len(outs)})
			return
		}
		var outs []wallet.LockedOutpoint
		if len(listed) > 0 {
			outs = listed
		} else if addr := strings.TrimSpace(body.Address); addr != "" {
			outs = disk.OwnedOutpointsForAddress(addr)
		} else if txid := strings.TrimSpace(body.TxID); txid != "" {
			one, err := lockedOutpointsFromBody([]utxoLockRef{{TxID: txid, Vout: body.Vout}})
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			outs = one
		} else {
			http.Error(w, "address, family_id, or txid is required", http.StatusBadRequest)
			return
		}
		if len(outs) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": 0})
			return
		}
		if err := disk.SetLockedOutpoints(body.Unlock, outs); err != nil {
			writeWalletToolError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(outs), "locked": !body.Unlock})
	})

	mux.HandleFunc("/api/wallet/family/qr", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		act, err := disk.FamilyActivationKey(r.URL.Query().Get("id"), mainnet)
		if err != nil {
			writeWalletToolError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, act)
	})

	mux.HandleFunc("/api/wallet/checks", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		switch r.Method {
		case http.MethodGet:
			rows := disk.ListBankChecks(p.PrivKeyWIFVersion)
			if rows == nil {
				rows = []wallet.BankCheck{}
			}
			writeJSON(w, http.StatusOK, rows)
		case http.MethodPost:
			if !requireWalletToolWrite(w, r) {
				return
			}
			var body struct {
				PayTo      string  `json:"pay_to"`
				Amount     float64 `json:"amount"`
				UnlockUnix int64   `json:"unlock_unix"`
				ExpireUnix int64   `json:"expire_unix"`
				Memo       string  `json:"memo"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			chk, err := disk.CreateBankCheck(p.ScriptHashAddrID, p.PrivKeyWIFVersion, wallet.CheckDraft{
				PayTo: body.PayTo, Amount: body.Amount, UnlockUnix: body.UnlockUnix,
				ExpireUnix: body.ExpireUnix, Memo: body.Memo,
			})
			if err != nil {
				writeWalletToolError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, chk)
		case http.MethodDelete:
			if !requireWalletToolWrite(w, r) {
				return
			}
			if err := disk.RemoveBankCheck(r.URL.Query().Get("id")); err != nil {
				writeWalletToolError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/wallet/checks/fund", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		if r.Method != http.MethodPost || !requireWalletToolWrite(w, r) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		var body struct {
			ID   string `json:"id"`
			TxID string `json:"txid"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if err := disk.MarkCheckFunded(body.ID, body.TxID); err != nil {
			writeWalletToolError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	mux.HandleFunc("/api/wallet/multisig", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, disk.ListMultisigs())
		case http.MethodPost:
			if !requireWalletToolWrite(w, r) {
				return
			}
			var body struct {
				Label     string   `json:"label"`
				NRequired int      `json:"n_required"`
				PubKeys   []string `json:"pubkeys"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			row, err := createMultisigWallet(cfg, disk, body.Label, body.NRequired, body.PubKeys)
			if err != nil {
				writeWalletToolError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, row)
		case http.MethodDelete:
			if !requireWalletToolWrite(w, r) {
				return
			}
			if err := disk.RemoveMultisig(r.URL.Query().Get("id")); err != nil {
				writeWalletToolError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/wallet/multisig/mykey", func(w http.ResponseWriter, r *http.Request) {
		disk := walletToolDisk(w, r, cfg, webGate)
		if disk == nil {
			return
		}
		if r.Method != http.MethodPost || !requireWalletToolWrite(w, r) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		addr, pub, path, err := disk.NewCosignerPubKey()
		if err != nil {
			writeWalletToolError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"address": addr, "pubkey": pub, "path": path})
	})
}

type utxoLockRef struct {
	TxID string `json:"txid"`
	Vout uint32 `json:"vout"`
}

func lockedOutpointsFromBody(rows []utxoLockRef) ([]wallet.LockedOutpoint, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]wallet.LockedOutpoint, 0, len(rows))
	for _, row := range rows {
		txid := strings.TrimSpace(row.TxID)
		raw, err := hex.DecodeString(strings.TrimPrefix(strings.ToLower(txid), "0x"))
		if err != nil || len(raw) != 32 {
			return nil, errors.New("txid must be 64 hex characters")
		}
		out = append(out, wallet.LockedOutpoint{TxID: txid, Vout: row.Vout})
	}
	return out, nil
}

func walletToolDisk(w http.ResponseWriter, r *http.Request, cfg StartConfig, webGate *websecurity.Gate) *wallet.Disk {
	if webGate != nil && !webGate.RequireUnlocked(w, r) {
		return nil
	}
	if !requireWalletRead(w, r) {
		return nil
	}
	disk := cfg.ActiveWallet()
	if disk == nil {
		http.Error(w, "wallet disabled", http.StatusBadRequest)
		return nil
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	return disk
}

func requireWalletToolWrite(w http.ResponseWriter, r *http.Request) bool {
	if !isLoopback(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func writeWalletToolError(w http.ResponseWriter, err error) {
	if errors.Is(err, wallet.ErrWalletLocked) {
		writeJSON(w, http.StatusLocked, map[string]any{"error": "wallet locked", "wallet_locked": true})
		return
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func walletToolParams(network string) (chain.Params, error) {
	net, err := chain.ParseNetwork(network)
	if err != nil {
		return chain.Params{}, err
	}
	return chain.ParamsFor(net)
}

func createMultisigWallet(cfg StartConfig, disk *wallet.Disk, label string, nRequired int, pubs []string) (wallet.MultisigWallet, error) {
	if cfg.RPCInvoke == nil {
		return wallet.MultisigWallet{}, errors.New("multisig is unavailable")
	}
	keys := make([]string, 0, len(pubs))
	for _, p := range pubs {
		p = strings.TrimSpace(p)
		if p != "" {
			keys = append(keys, p)
		}
	}
	nJ, err := json.Marshal(nRequired)
	if err != nil {
		return wallet.MultisigWallet{}, err
	}
	kJ, err := json.Marshal(keys)
	if err != nil {
		return wallet.MultisigWallet{}, err
	}
	out := cfg.RPCInvoke("createmultisig", []json.RawMessage{nJ, kJ})
	if msg, code := rpcResultErr(out); code != 0 {
		if msg == "" {
			msg = "could not build the multisig address"
		}
		return wallet.MultisigWallet{}, errors.New(msg)
	}
	res, _ := out["result"].(map[string]interface{})
	addr, _ := res["address"].(string)
	redeem, _ := res["redeemScript"].(string)
	if addr == "" || redeem == "" {
		return wallet.MultisigWallet{}, errors.New("could not build the multisig address")
	}
	return disk.SaveMultisig(label, nRequired, addr, redeem, keys)
}

type familyMemberView struct {
	wallet.FamilyMember
	Balance     float64 `json:"balance"`
	UtxoCount   int     `json:"utxo_count"`
	SpendLocked bool    `json:"spend_locked"`
}

func familyMemberViews(cfg StartConfig, disk *wallet.Disk) []familyMemberView {
	rows := disk.ListFamilyMembers()
	out := make([]familyMemberView, 0, len(rows))
	for _, m := range rows {
		// Balance comes from coins this wallet already tracks. The address index
		// can block for a long time during sync, which left the list looking empty.
		koinu, n := disk.OwnedBalanceForAddress(m.Address)
		out = append(out, familyMemberView{
			FamilyMember: m,
			Balance:      float64(koinu) / 1e8,
			UtxoCount:    n,
			SpendLocked:  !m.SpendUnlocked,
		})
	}
	if out == nil {
		out = []familyMemberView{}
	}
	return out
}
