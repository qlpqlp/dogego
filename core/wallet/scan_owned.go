// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"

	"dogego/consensus"
	"dogego/store"
	"dogego/wire"
)

// applyStoredSpends removes coins spent by wallet sends below beforeHeight when
// the spending transaction bytes were stored. Receives alone cannot tell a spent
// coin from an unspent one.
func applyStoredSpends(owned map[[36]byte]walletCoin, rows []ScannedTx, beforeHeight int64, lookup func(txid string) (string, bool)) {
	if len(owned) == 0 || lookup == nil {
		return
	}
	for _, r := range rows {
		if r.Category != "send" || r.TxID == "" || r.BlockHeight < 0 || r.BlockHeight >= beforeHeight {
			continue
		}
		hexStr, ok := lookup(r.TxID)
		if !ok || hexStr == "" {
			continue
		}
		raw, err := hex.DecodeString(hexStr)
		if err != nil || len(raw) == 0 {
			continue
		}
		tx, err := wire.ReadTx(bytes.NewReader(raw))
		if err != nil || tx == nil {
			continue
		}
		for _, in := range tx.Vin {
			if consensus.IsNullOutpoint(&in) {
				continue
			}
			delete(owned, walletOutpointKey(in.PrevHash, in.PrevIdx))
		}
	}
}

func seedOwnedFromPriorReceives(
	owned map[[36]byte]walletCoin,
	prior []ScannedTx,
	scriptSet map[string][]byte,
	addrByScript map[string]string,
) {
	if len(prior) == 0 {
		return
	}
	addrToScriptKey := make(map[string]string, len(addrByScript))
	for scriptKey, addr := range addrByScript {
		if addr != "" {
			addrToScriptKey[addr] = scriptKey
		}
	}
	for _, r := range prior {
		if r.Category != "receive" || r.BlockHeight < 0 || r.TxID == "" {
			continue
		}
		scriptKey, ok := addrToScriptKey[r.Address]
		if !ok {
			continue
		}
		pk := scriptSet[scriptKey]
		if len(pk) == 0 {
			continue
		}
		var prevHash [32]byte
		if err := consensus.DecodeDisplayTxid(r.TxID, &prevHash); err != nil {
			continue
		}
		key := walletOutpointKey(prevHash, r.Vout)
		if _, exists := owned[key]; exists {
			continue
		}
		owned[key] = walletCoin{
			value:  r.AmountKoinu,
			script: pk,
			addr:   r.Address,
			height: r.BlockHeight,
		}
	}
}

// dropOwnedAbsentFromChainstate removes seeded receives that chainstate has
// already spent. A receive row alone cannot tell those apart, and a scan that
// starts above the spend never walks the spending block again.
func dropOwnedAbsentFromChainstate(owned map[[36]byte]walletCoin, utxo *store.UtxoCache) error {
	if len(owned) == 0 || utxo == nil {
		return nil
	}
	tip := utxo.TipHeight()
	if tip < 0 {
		return nil
	}
	for k, c := range owned {
		if c.height < 0 || c.height > tip {
			continue
		}
		var hash [32]byte
		copy(hash[:], k[:32])
		vout := binary.LittleEndian.Uint32(k[32:])
		live, err := utxo.OutpointUnspent(hash, vout)
		if err != nil {
			return err
		}
		if !live {
			delete(owned, k)
		}
	}
	return nil
}
