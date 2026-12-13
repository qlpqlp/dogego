// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/json"
	"strings"
	"testing"

	"dogego/store"
)

func TestGetRawTransactionVerboseHasAddressesAndNumericFlag(t *testing.T) {
	j, rs := testOnlyVerbosity3Block(t)
	ix, err := store.OpenTxIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blk, code, msg := execGetBlock(j, rs, nil, "main", nil, []json.RawMessage{json.RawMessage(`0`), json.RawMessage(`1`)})
	if code != 0 {
		t.Fatalf("getblock: %d %s", code, msg)
	}
	m := blk.(map[string]interface{})
	txids := m["tx"].([]string)
	bh := m["hash"].(string)
	q := func(s string) json.RawMessage { return json.RawMessage(`"` + s + `"`) }

	for _, flag := range []string{`1`, `true`} {
		res, code, msg := execGetRawTransactionChain("main", ix, rs, j, nil, nil, []json.RawMessage{q(txids[1]), json.RawMessage(flag), q(bh)})
		if code != 0 {
			t.Fatalf("verbose %s: %d %s", flag, code, msg)
		}
		b, _ := json.Marshal(res)
		var out struct {
			Vout []struct {
				ScriptPubKey struct {
					Addresses []string `json:"addresses"`
				} `json:"scriptPubKey"`
			} `json:"vout"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Vout) != 1 || len(out.Vout[0].ScriptPubKey.Addresses) != 1 || !strings.HasPrefix(out.Vout[0].ScriptPubKey.Addresses[0], "D") {
			t.Fatalf("verbose %s: mainnet address missing: %s", flag, b)
		}
	}
	res, code, msg := execGetRawTransactionChain("main", ix, rs, j, nil, nil, []json.RawMessage{q(txids[1]), json.RawMessage(`0`), q(bh)})
	if code != 0 {
		t.Fatalf("verbose 0: %d %s", code, msg)
	}
	if _, ok := res.(string); !ok {
		t.Fatalf("verbose 0 should be hex, got %T", res)
	}
}
