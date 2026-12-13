// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package ui

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// utxoPageTestSnapshot is a test-only fixture: synthetic coins that exercise the
// filter, sort and paging logic. It is never chain data.
func utxoPageTestSnapshot() *utxoPageSnapshot {
	snap := &utxoPageSnapshot{at: time.Now(), sorted: map[string][]int32{}}
	add := func(txid string, vout uint32, addr string, koinu, conf int64, spendable bool, label string) {
		c := utxoPageCoin{
			txid: txid, vout: vout, address: addr, koinu: koinu, conf: conf, spendable: spendable,
			info: walletUtxoMeta{Kind: "receive", Label: label},
		}
		c.search = strings.ToLower(c.address + " " + c.info.Label)
		snap.coins = append(snap.coins, c)
		snap.koinu += koinu
	}
	// Address A: 250 small coins (1..250 DOGE), the newest has 0 confirmations.
	for i := 0; i < 250; i++ {
		add(fmt.Sprintf("aa%062x", i), 0, "DTestAddrA", int64(i+1)*1e8, int64(i), i > 0, "Hot")
	}
	add(strings.Repeat("bb", 32), 1, "DTestAddrB", 5000*1e8, 900, true, "Cold")
	add(strings.Repeat("cc", 32), 2, "DTestAddrC", 300*1e8, 10, true, "")
	return snap
}

func utxoPageGet(t *testing.T, snap *utxoPageSnapshot, query string) map[string]interface{} {
	t.Helper()
	return utxoPageResponse(snap, httptest.NewRequest("GET", "/api/wallet/utxos/page?"+query, nil))
}

func TestUtxoPageCoinsPagedAndSorted(t *testing.T) {
	snap := utxoPageTestSnapshot()
	out := utxoPageGet(t, snap, "view=coins&limit=100")
	coins := out["coins"].([]map[string]interface{})
	if len(coins) != 100 || out["total"].(int) != 252 {
		t.Fatalf("page len=%d total=%v", len(coins), out["total"])
	}
	if coins[0]["address"] != "DTestAddrB" || coins[1]["address"] != "DTestAddrC" {
		t.Fatalf("default sort must be largest first, got %v %v", coins[0]["address"], coins[1]["address"])
	}
	last := utxoPageGet(t, snap, "view=coins&offset=200&limit=100")["coins"].([]map[string]interface{})
	if len(last) != 52 {
		t.Fatalf("last page len=%d want 52", len(last))
	}
	asc := utxoPageGet(t, snap, "view=coins&sort=amount_asc&limit=1")["coins"].([]map[string]interface{})
	if asc[0]["amount"].(float64) != 1 {
		t.Fatalf("amount_asc first=%v want 1", asc[0]["amount"])
	}
	oldest := utxoPageGet(t, snap, "view=coins&sort=oldest&limit=1")["coins"].([]map[string]interface{})
	if oldest[0]["address"] != "DTestAddrB" {
		t.Fatalf("oldest first=%v", oldest[0]["address"])
	}
}

func TestUtxoPageFilters(t *testing.T) {
	snap := utxoPageTestSnapshot()
	out := utxoPageGet(t, snap, "view=coins&min=100&max=300")
	if out["total"].(int) != 152 {
		t.Fatalf("100..300 DOGE total=%v want 152", out["total"])
	}
	if got := utxoPageGet(t, snap, "view=coins&q=cold")["total"].(int); got != 1 {
		t.Fatalf("label search total=%d want 1", got)
	}
	if got := utxoPageGet(t, snap, "view=coins&q="+strings.Repeat("cc", 4))["total"].(int); got != 1 {
		t.Fatalf("txid prefix search total=%d want 1", got)
	}
	if got := utxoPageGet(t, snap, "view=coins&spendable=1&address=DTestAddrA")["total"].(int); got != 249 {
		t.Fatalf("spendable on A total=%d want 249", got)
	}
}

func TestUtxoPageGroups(t *testing.T) {
	snap := utxoPageTestSnapshot()
	out := utxoPageGet(t, snap, "view=groups")
	groups := out["groups"].([]map[string]interface{})
	if out["groups_total"].(int) != 3 || groups[0]["address"] != "DTestAddrA" {
		t.Fatalf("groups=%v first=%v", out["groups_total"], groups[0]["address"])
	}
	if groups[0]["count"].(int) != 250 || groups[0]["spendable_count"].(int) != 249 {
		t.Fatalf("group A count=%v spendable=%v", groups[0]["count"], groups[0]["spendable_count"])
	}
	asc := utxoPageGet(t, snap, "view=groups&sort=amount_asc")["groups"].([]map[string]interface{})
	if asc[0]["address"] != "DTestAddrC" {
		t.Fatalf("amount_asc first group=%v", asc[0]["address"])
	}
	byCount := utxoPageGet(t, snap, "view=groups&sort=count")["groups"].([]map[string]interface{})
	if byCount[0]["address"] != "DTestAddrA" {
		t.Fatalf("count first group=%v", byCount[0]["address"])
	}
}

func TestUtxoPageKeysSkipUnspendableAndCap(t *testing.T) {
	snap := utxoPageTestSnapshot()
	out := utxoPageGet(t, snap, "view=keys&address=DTestAddrA")
	keys := out["keys"].([]map[string]interface{})
	if len(keys) != 249 || out["truncated"].(bool) {
		t.Fatalf("keys=%d truncated=%v", len(keys), out["truncated"])
	}
	for _, k := range keys {
		if k["address"] != "DTestAddrA" {
			t.Fatalf("key without address: %v", k)
		}
	}
	big := &utxoPageSnapshot{at: time.Now(), sorted: map[string][]int32{}}
	for i := 0; i < utxoPageMaxKeys+10; i++ {
		big.coins = append(big.coins, utxoPageCoin{txid: fmt.Sprintf("%064x", i), address: "DTestAddrA", koinu: 1e8, spendable: true})
	}
	capped := utxoPageGet(t, big, "view=keys")
	if len(capped["keys"].([]map[string]interface{})) != utxoPageMaxKeys || !capped["truncated"].(bool) || capped["total"].(int) != utxoPageMaxKeys+10 {
		t.Fatalf("cap: keys=%d truncated=%v total=%v", len(capped["keys"].([]map[string]interface{})), capped["truncated"], capped["total"])
	}
}
