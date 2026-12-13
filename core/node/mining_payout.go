// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"dogego/applog"
	"dogego/chain"
)

// miningPayout is the coinbase address solo mining and generate pay on this run.
// Source is "miningaddress" when dogecoinconf.json supplied a valid P2PKH for
// this network, or "wallet" when the built-in receive address is the fallback.
type miningPayout struct {
	Addr   string
	Source string
}

func loadCoinbasePay(v *atomic.Value) miningPayout {
	if v == nil {
		return miningPayout{}
	}
	x := v.Load()
	if x == nil {
		return miningPayout{}
	}
	p, _ := x.(miningPayout)
	return p
}

// resolveMiningPayout picks the coinbase address. A valid configured P2PKH wins
// over the wallet receive address. An empty or invalid miningaddress falls
// back to the wallet. warn is set when the configured value was rejected.
func resolveMiningPayout(p chain.Params, configured, walletAddr string) (miningPayout, string) {
	configured = strings.TrimSpace(configured)
	walletAddr = strings.TrimSpace(walletAddr)
	if configured != "" {
		if validMiningP2PKH(p, configured) {
			return miningPayout{Addr: configured, Source: "miningaddress"}, ""
		}
		why := "miningaddress is not a valid P2PKH address for this network"
		if walletAddr != "" {
			return miningPayout{Addr: walletAddr, Source: "wallet"}, why
		}
		return miningPayout{}, why
	}
	if walletAddr != "" {
		return miningPayout{Addr: walletAddr, Source: "wallet"}, ""
	}
	return miningPayout{}, ""
}

func validMiningP2PKH(p chain.Params, addr string) bool {
	if p.PubkeyHashAddrID == 0 {
		return false
	}
	v, _, err := chain.Base58CheckDecode(addr)
	return err == nil && v == p.PubkeyHashAddrID
}

func miningPayoutPhrase(addr, source string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	switch strings.TrimSpace(source) {
	case "miningaddress":
		return "coinbase pays configured miningaddress " + addr
	case "wallet":
		return "coinbase pays wallet receive address " + addr
	default:
		return "coinbase pays " + addr
	}
}

func (pay miningPayout) logLine(warn string) string {
	warn = strings.TrimSpace(warn)
	if warn != "" {
		if pay.Addr != "" && pay.Source == "wallet" {
			return warn + "; coinbase pays wallet receive address " + pay.Addr
		}
		return warn + "; coinbase has no payout address"
	}
	switch pay.Source {
	case "miningaddress":
		return "coinbase pays configured miningaddress " + pay.Addr
	case "wallet":
		return "coinbase pays wallet receive address " + pay.Addr + " (miningaddress empty)"
	default:
		return "no coinbase payout address (enable the wallet or set miningaddress)"
	}
}

// noteMiningPayout logs the chosen coinbase address once. A configured
// miningaddress is always logged. The wallet fallback is logged when mining
// is enabled for this run.
func noteMiningPayout(logged *atomic.Bool, pay miningPayout, warn string, mine bool) {
	warn = strings.TrimSpace(warn)
	if warn == "" && pay.Source != "miningaddress" && !mine {
		return
	}
	if logged != nil && !logged.CompareAndSwap(false, true) {
		return
	}
	msg := pay.logLine(warn)
	applog.Line("mining", msg)
	fmt.Fprintln(os.Stderr, "DogeGo: mining: "+msg)
}
