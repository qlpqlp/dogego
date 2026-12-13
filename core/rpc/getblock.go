// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/hex"
	"encoding/json"
	"fmt"

	"dogego/chain"
	"dogego/consensus"
	"dogego/pow"
	"dogego/primitives"
	"dogego/store"
	"dogego/wire"
)

// txidToRPC returns the reversed-byte-order hex string used in Bitcoin-style RPC tx lists.
func txidToRPC(h [32]byte) string {
	b := make([]byte, 32)
	for i := 0; i < 32; i++ {
		b[i] = h[31-i]
	}
	return hex.EncodeToString(b)
}

// parseGetBlockVerbosity reads the second getblock argument. Dogecoin Core 1.14
// takes a boolean "verbose"; Bitcoin Core 0.15+ takes verbosity 0-3, where 3
// adds each input's spent output as "prevout".
func parseGetBlockVerbosity(params []json.RawMessage) (int, error) {
	if len(params) < 2 || string(params[1]) == "null" {
		return 1, nil
	}
	var b bool
	if err := json.Unmarshal(params[1], &b); err == nil {
		if b {
			return 1, nil
		}
		return 0, nil
	}
	var v float64
	if err := json.Unmarshal(params[1], &v); err != nil {
		return 0, fmt.Errorf("getblock: verbosity must be a boolean or 0-3")
	}
	if v != float64(int(v)) || v < 0 || v > 3 {
		return 0, fmt.Errorf("getblock: verbosity must be 0, 1, 2, or 3")
	}
	return int(v), nil
}

// execGetBlock implements getblock without a tx index; verbosity 3 then
// resolves prevouts only from earlier transactions in the same block.
func execGetBlock(j HeaderJournal, raw *store.RawBlockStore, aux *store.HeaderAuxJournal, chainName string, paths *DataPaths, params []json.RawMessage) (result interface{}, errCode int, errMsg string) {
	return execGetBlockIndexed(j, raw, nil, aux, chainName, paths, params)
}

// execGetBlockIndexed implements getblock (verbosity 0 = hex, 1 = txid list,
// 2 = full tx objects, 3 = full tx objects with prevout and fee).
func execGetBlockIndexed(j HeaderJournal, raw *store.RawBlockStore, txIndex *store.TxIndex, aux *store.HeaderAuxJournal, chainName string, paths *DataPaths, params []json.RawMessage) (result interface{}, errCode int, errMsg string) {
	if raw == nil {
		return nil, -18, "getblock: block store not available"
	}
	hashLE, height, err := resolveBlockLocation(j, params)
	if err != nil {
		return nil, -8, err.Error()
	}
	verbosity, err := parseGetBlockVerbosity(params)
	if err != nil {
		return nil, -8, err.Error()
	}
	payload, err := loadBlockPayload(raw, hashLE)
	if err != nil {
		return nil, -5, "getblock: block not stored on disk (headers-only or outside fetched range)"
	}
	if err := wire.ValidateBlockPayload(payload, hashLE); err != nil {
		return nil, -8, "getblock: invalid stored block: " + err.Error()
	}
	if verbosity == 0 {
		return hex.EncodeToString(payload), 0, ""
	}
	hdr, err := wire.BlockHeaderFromPayload(payload)
	if err != nil {
		return nil, -8, "getblock: corrupt stored block: " + err.Error()
	}
	chainTip, _, _ := activeChainFromJournal(j, raw, paths)
	if verbosity == 1 {
		txids, err := wire.RPCTxidsFromPayload(payload)
		if err != nil {
			return nil, -8, "getblock: " + err.Error()
		}
		return buildGetBlockJSON(j, hdr, payload, txids, height, aux, chainTip, paths), 0, ""
	}
	txids, err := wire.RPCTxidsFromPayload(payload)
	if err != nil {
		return nil, -8, "getblock: " + err.Error()
	}
	m := buildGetBlockJSON(j, hdr, payload, txids, height, aux, chainTip, paths)
	var prev *blockPrevOuts
	if verbosity == 3 {
		prev = newBlockPrevOuts(j, raw, txIndex, height)
	}
	arr := make([]interface{}, 0, len(txids))
	if err := wire.ForEachBlockTx(payload, func(_ uint32, tx *wire.Tx) error {
		jm, err := txToRPCJSONChain(tx, chainName)
		if err != nil {
			return err
		}
		if prev != nil {
			prev.attach(tx, jm, chainName)
		}
		arr = append(arr, jm)
		return nil
	}); err != nil {
		return nil, -8, "getblock: " + err.Error()
	}
	m["tx"] = arr
	return m, 0, ""
}

// blockPrevOuts resolves the outputs a block's inputs spend, for getblock
// verbosity 3. Outputs created earlier in the same block come first, then the
// tx index. An input whose prevout cannot be read gets no "prevout" field, and
// that transaction gets no "fee".
type blockPrevOuts struct {
	j        HeaderJournal
	raw      *store.RawBlockStore
	txIndex  *store.TxIndex
	height   int64
	inBlock  map[[32]byte]*wire.Tx
	coinbase map[[32]byte]bool
	blocks   map[[32]byte][]byte
	heights  map[[32]byte]int64
}

type resolvedPrevOut struct {
	out       wire.TxOut
	height    int64
	generated bool
}

func newBlockPrevOuts(j HeaderJournal, raw *store.RawBlockStore, txIndex *store.TxIndex, height int64) *blockPrevOuts {
	return &blockPrevOuts{
		j: j, raw: raw, txIndex: txIndex, height: height,
		inBlock:  map[[32]byte]*wire.Tx{},
		coinbase: map[[32]byte]bool{},
		blocks:   map[[32]byte][]byte{},
		heights:  map[[32]byte]int64{},
	}
}

// blockPrevOutCacheBlocks bounds the bodies one call keeps for inputs that
// spend from the same older block.
const blockPrevOutCacheBlocks = 64

func (b *blockPrevOuts) lookup(prevHash [32]byte, idx uint32) (resolvedPrevOut, bool) {
	if tx, ok := b.inBlock[prevHash]; ok {
		if int(idx) >= len(tx.Vout) {
			return resolvedPrevOut{}, false
		}
		return resolvedPrevOut{out: tx.Vout[idx], height: b.height, generated: b.coinbase[prevHash]}, true
	}
	if b.txIndex == nil {
		return resolvedPrevOut{}, false
	}
	hit, err := b.txIndex.LookupHit(txidToRPC(prevHash))
	if err != nil {
		return resolvedPrevOut{}, false
	}
	var tx *wire.Tx
	if len(hit.TxRaw) > 0 {
		tx, err = wire.DeserializeTx(hit.TxRaw)
	} else if b.raw != nil {
		payload, ok := b.blocks[hit.BlockHashLE]
		if !ok {
			payload, err = b.raw.Get(hit.BlockHashLE)
			if err == nil {
				if len(b.blocks) >= blockPrevOutCacheBlocks {
					b.blocks = map[[32]byte][]byte{}
				}
				b.blocks[hit.BlockHashLE] = payload
			}
		}
		if err == nil {
			tx, _, err = wire.ReadTxAtIndex(payload, hit.TxIndex)
		}
	} else {
		return resolvedPrevOut{}, false
	}
	if err != nil || tx == nil || int(idx) >= len(tx.Vout) {
		return resolvedPrevOut{}, false
	}
	h, ok := b.heights[hit.BlockHashLE]
	if !ok {
		h = -1
		if b.j != nil {
			if hh, err := b.j.HeightByDisplayHash(txidToRPC(hit.BlockHashLE)); err == nil {
				h = hh
			}
		}
		b.heights[hit.BlockHashLE] = h
	}
	return resolvedPrevOut{out: tx.Vout[idx], height: h, generated: hit.TxIndex == 0}, true
}

// attach adds Core's verbosity-3 "prevout" to each input and "fee" when every
// input resolved, then records tx so later transactions in the block can
// spend it.
func (b *blockPrevOuts) attach(tx *wire.Tx, jm map[string]interface{}, chainName string) {
	txh := tx.TxHash()
	cb := isCoinbaseTx(tx)
	defer func() {
		b.inBlock[txh] = tx
		b.coinbase[txh] = cb
	}()
	if cb {
		return
	}
	vin, _ := jm["vin"].([]interface{})
	var spkParams chain.Params
	if net, err := networkFromRPCChainName(chainName); err == nil {
		if p, err := chain.ParamsFor(net); err == nil {
			spkParams = p
		}
	}
	var in, out int64
	all := true
	for i := range tx.Vin {
		p, ok := b.lookup(tx.Vin[i].PrevHash, tx.Vin[i].PrevIdx)
		if !ok {
			all = false
			continue
		}
		in += p.out.Value
		if i < len(vin) {
			if m, ok := vin[i].(map[string]interface{}); ok {
				m["prevout"] = map[string]interface{}{
					"generated":    p.generated,
					"height":       p.height,
					"value":        float64(p.out.Value) / 1e8,
					"scriptPubKey": scriptPubKeyRPC(p.out.PkScript, spkParams),
				}
			}
		}
	}
	if !all {
		return
	}
	for _, o := range tx.Vout {
		out += o.Value
	}
	if in >= out {
		jm["fee"] = float64(in-out) / 1e8
	}
}

func buildGetBlockJSON(j HeaderJournal, hdr primitives.BlockHeader, raw []byte, txids []string, height int64, aux *store.HeaderAuxJournal, confirmTip int64, paths *DataPaths) map[string]interface{} {
	h80 := hdr.EncodeWire80()
	bitsU := hdr.Bits
	diff := float64(0)
	if d, err := pow.DifficultyFromCompact(bitsU); err == nil {
		diff = d
	}
	conf := int64(1)
	if height >= 0 && confirmTip >= height {
		conf = confirmTip - height + 1
	}
	if txids == nil {
		txids = []string{}
	}
	nextHash := interface{}(nil)
	if height >= 0 {
		if nh80, err := j.ReadHeaderAt(height + 1); err == nil {
			nextHash = pow.BlockHashHex(nh80)
		}
	}
	cw := chainworkHexAt(j, height, paths)
	mediantime := int64(hdr.Timestamp)
	if m, err := headerMedianTimePast(j, height); err == nil {
		mediantime = m
	}
	sz := len(raw)
	// Legacy Dogecoin blocks: RPC weight matches Core non-witness rule (4 × serialized block bytes).
	blkWeight := 4 * sz
	out := map[string]interface{}{
		"hash":              pow.BlockHashHex(h80[:]),
		"confirmations":     conf,
		"strippedsize":      sz,
		"size":              sz,
		"weight":            blkWeight,
		"height":            height,
		"version":           hdr.Version,
		"versionHex":        fmt.Sprintf("%08x", uint32(hdr.Version)),
		"merkleroot":        pow.LEUint256DisplayHex(hdr.MerkleRoot[:]),
		"tx":                txids,
		"time":              int64(hdr.Timestamp),
		"mediantime":        mediantime,
		"nonce":             hdr.Nonce,
		"bits":              fmt.Sprintf("%08x", bitsU),
		"difficulty":        diff,
		"chainwork":         cw,
		"nTx":               len(txids),
		"previousblockhash": pow.LEUint256DisplayHex(hdr.PrevBlock[:]),
		"nextblockhash":     nextHash,
		"dogego_note":       "Block from native rawblocks store (validated on connect when chain caught up); weight = 4× serialized size (legacy Dogecoin RPC rule)",
	}
	attachAuxPowField(out, nil, aux, height)
	return out
}

func isCoinbaseInput(in *wire.TxIn) bool {
	var z [32]byte
	return in.PrevIdx == 0xffffffff && in.PrevHash == z
}

// txToRPCJSON builds a Core-shaped transaction object (decoderawtransaction / getblock verbosity 2).
func txToRPCJSON(tx *wire.Tx) (map[string]interface{}, error) {
	return txToRPCJSONChain(tx, "")
}

// txToRPCJSONChain adds network-aware scriptPubKey addresses when chainName is set.
func txToRPCJSONChain(tx *wire.Tx, chainName string) (map[string]interface{}, error) {
	ser, err := tx.Serialize()
	if err != nil {
		return nil, err
	}
	txh := tx.TxHash()
	wth := tx.WTxHash()
	sz, err := wire.TransactionTotalSize(tx)
	if err != nil {
		return nil, err
	}
	vs, err := wire.TransactionVirtualSize(tx)
	if err != nil {
		return nil, err
	}
	weight, err := wire.TransactionWeight(tx)
	if err != nil {
		return nil, err
	}
	var spkParams chain.Params
	if chainName != "" {
		if net, err := networkFromRPCChainName(chainName); err == nil {
			if p, err := chain.ParamsFor(net); err == nil {
				spkParams = p
			}
		}
	}
	vin := make([]interface{}, len(tx.Vin))
	for i := range tx.Vin {
		in := &tx.Vin[i]
		if isCoinbaseInput(in) {
			vin[i] = map[string]interface{}{
				"coinbase": hex.EncodeToString(in.Script),
				"sequence": in.Sequence,
			}
			continue
		}
		m := map[string]interface{}{
			"txid":      txidToRPC(in.PrevHash),
			"vout":      in.PrevIdx,
			"scriptSig": scriptSigRPC(in.Script),
			"sequence":  in.Sequence,
		}
		if len(in.Witness) > 0 {
			wh := make([]string, len(in.Witness))
			for k, w := range in.Witness {
				wh[k] = hex.EncodeToString(w)
			}
			m["txinwitness"] = wh
		}
		vin[i] = m
	}
	vout := make([]interface{}, len(tx.Vout))
	for i := range tx.Vout {
		o := &tx.Vout[i]
		spk := scriptPubKeyRPC(o.PkScript, spkParams)
		vout[i] = map[string]interface{}{
			"value":        float64(o.Value) / 1e8,
			"n":            i,
			"scriptPubKey": spk,
		}
	}
	note := "Dogecoin does not enable segwit - witness txs are rejected at mempool/P2P admission."
	if !tx.HasWitness() {
		note = "Legacy transaction (no witness stacks)."
	}
	return map[string]interface{}{
		"txid":        txidToRPC(txh),
		"hash":        txidToRPC(wth),
		"version":     tx.Version,
		"size":        sz,
		"vsize":       vs,
		"weight":      weight,
		"locktime":    tx.LockTime,
		"vin":         vin,
		"vout":        vout,
		"hex":         hex.EncodeToString(ser),
		"dogego_note": note,
	}, nil
}

func scriptSigRPC(script []byte) map[string]interface{} {
	out := map[string]interface{}{
		"hex": hex.EncodeToString(script),
		"asm": scriptToASM(script),
	}
	metas := consensus.ScriptSigRedeemMetas(script)
	if len(metas) > 0 {
		enriched := make([]interface{}, len(metas))
		for i, m := range metas {
			entry := make(map[string]interface{}, len(m)+1)
			for k, v := range m {
				entry[k] = v
			}
			if idx, ok := m["dogego_push_index"].(int); ok {
				if pushes, err := consensus.ScriptSigPushes(script); err == nil && idx < len(pushes) {
					entry["hex"] = hex.EncodeToString(pushes[idx])
				}
			}
			enriched[i] = entry
		}
		out["dogego_redeem_pushes"] = enriched
		out["dogego_redeem"] = enriched[len(enriched)-1]
	} else if redeem, err := consensus.LastScriptPush(script); err == nil && len(redeem) > 0 {
		if meta := consensus.RedeemScriptMeta(redeem); meta != nil {
			out["dogego_redeem"] = meta
		}
	}
	return out
}

func loadBlockPayload(raw *store.RawBlockStore, hashLE [32]byte) ([]byte, error) {
	if raw == nil {
		return nil, fmt.Errorf("block not in store")
	}
	return raw.Get(hashLE)
}

func scriptPubKeyRPC(script []byte, p chain.Params) map[string]interface{} {
	if p.PubkeyHashAddrID == 0 && p.ScriptHashAddrID == 0 {
		return map[string]interface{}{
			"hex":       hex.EncodeToString(script),
			"asm":       scriptToASM(script),
			"type":      "nonstandard",
			"addresses": []interface{}{},
		}
	}
	return scriptPubKeyDecode(script, p)
}
