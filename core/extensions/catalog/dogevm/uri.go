// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package dogevm

import (
	"fmt"
	"net/url"
	"strings"

	"dogego/extensions/catalog/dogevm/vmwallet"
	"github.com/btcsuite/btcd/btcutil"
)

const (
	SchemeDogecoin   = "dogecoin"
	SchemeDogecoinVM = "dogecoinvm"
)

// PaymentURI is a DIP-21 style payment request (extension-scoped).
type PaymentURI struct {
	Scheme  string // dogecoin | dogecoinvm
	Address string
	Amount  string
	Label   string
	Message string
}

// MakePaymentURI builds dogecoinvm:ADDRESS[?…] or dogecoin:ADDRESS[?…] (DIP-21).
// amount is DOGE decimal string; empty omits the query key.
func MakePaymentURI(scheme, address, amount, label, message string) (string, error) {
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme == "" {
		scheme = SchemeDogecoinVM
	}
	if scheme != SchemeDogecoin && scheme != SchemeDogecoinVM {
		return "", fmt.Errorf("scheme must be %s or %s", SchemeDogecoin, SchemeDogecoinVM)
	}
	address = strings.TrimSpace(address)
	if address == "" {
		return "", fmt.Errorf("address required")
	}
	if _, err := btcutil.DecodeAddress(address, &vmwallet.DogeMainNetParams); err != nil {
		return "", fmt.Errorf("invalid address: %w", err)
	}
	out := scheme + ":" + address
	q := url.Values{}
	if a := strings.TrimSpace(amount); a != "" {
		q.Set("amount", a)
	}
	if l := strings.TrimSpace(label); l != "" {
		q.Set("label", l)
	}
	if m := strings.TrimSpace(message); m != "" {
		q.Set("message", m)
	}
	if enc := q.Encode(); enc != "" {
		out += "?" + enc
	}
	return out, nil
}

// ParsePaymentURI parses dogecoin: / dogecoinvm: URIs (no // authority).
// Extension-only: dogecoinvm must never be stripped to pay Dogecoin L1.
func ParsePaymentURI(raw string) (PaymentURI, error) {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	var scheme string
	switch {
	case strings.HasPrefix(lower, SchemeDogecoinVM+":"):
		scheme = SchemeDogecoinVM
		raw = raw[len(SchemeDogecoinVM)+1:]
	case strings.HasPrefix(lower, SchemeDogecoin+":"):
		scheme = SchemeDogecoin
		raw = raw[len(SchemeDogecoin)+1:]
	default:
		return PaymentURI{}, fmt.Errorf("unsupported scheme (want dogecoin: or dogecoinvm:)")
	}
	raw = strings.TrimPrefix(raw, "//")
	raw = strings.TrimSpace(raw)
	addrPart := raw
	query := ""
	if i := strings.Index(raw, "?"); i >= 0 {
		addrPart = raw[:i]
		query = raw[i+1:]
	}
	addrPart = strings.TrimSpace(addrPart)
	if addrPart == "" {
		return PaymentURI{}, fmt.Errorf("missing address")
	}
	if _, err := btcutil.DecodeAddress(addrPart, &vmwallet.DogeMainNetParams); err != nil {
		return PaymentURI{}, fmt.Errorf("invalid address: %w", err)
	}
	out := PaymentURI{Scheme: scheme, Address: addrPart}
	if query != "" {
		if v, err := url.ParseQuery(query); err == nil {
			out.Amount = strings.TrimSpace(v.Get("amount"))
			out.Label = strings.TrimSpace(v.Get("label"))
			out.Message = strings.TrimSpace(v.Get("message"))
			for key := range v {
				if strings.HasPrefix(key, "req-") {
					return PaymentURI{}, fmt.Errorf("unsupported required parameter %q", key)
				}
			}
		}
	}
	return out, nil
}
