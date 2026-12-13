// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"dogego/chain"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/mining"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// SoloMineOpts configures one in-process solo block attempt.
type SoloMineOpts struct {
	PreferGPU bool
	MaxTries  uint64
	Ctx       context.Context
}

// MineAndSubmitSoloBlock mines the next tip block (legacy or AuxPoW) and submits it.
func MineAndSubmitSoloBlock(
	j HeaderJournal,
	aux *store.HeaderAuxJournal,
	raw *store.RawBlockStore,
	paths *DataPaths,
	pool *mempool.Pool,
	txIndex *store.TxIndex,
	chainName string,
	h160 [20]byte,
	opts SoloMineOpts,
) (display string, backend string, err error) {
	hj, ok := j.(*store.HeaderJournal)
	if !ok || hj == nil || raw == nil {
		return "", "", errMiningJournalUnavailable{}
	}
	net, err := networkFromRPCChainName(chainName)
	if err != nil {
		return "", "", err
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return "", "", err
	}
	tip, _, _ := activeChainFromJournal(hj, raw, paths)
	next := tip + 1
	dc := consensus.LookupConsensus(net, next)
	ctx := opts.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	maxTries := opts.MaxTries
	if maxTries == 0 {
		if p.IsRebootTestnet() {
			maxTries = rebootTestnetGenerateMaxTries
		} else {
			maxTries = 1 << 28 // continuous-ish mainnet rounds
		}
	}

	var payload []byte
	var info mining.DeviceInfo
	if dc.AllowLegacyBlocks {
		display, payload, info, err = mineLegacyBlockInProcess(hj, raw, paths, pool, txIndex, p, net, h160, ctx, opts.PreferGPU, maxTries)
	} else {
		display, payload, info, err = mineAuxPowBlockInProcess(hj, raw, paths, pool, txIndex, p, net, h160, ctx, opts.PreferGPU, maxTries)
	}
	if err != nil {
		return "", info.Backend, err
	}
	res, code, msg := execSubmitBlock(j, aux, raw, paths, chainName, []json.RawMessage{
		json.RawMessage(`"` + hex.EncodeToString(payload) + `"`),
	})
	if code != 0 {
		return "", info.Backend, &rpcMiningError{msg: msg}
	}
	if s, ok := res.(string); ok && s != "" {
		return "", info.Backend, errSubmitRejected{s}
	}
	mining.NoteBlockFound()
	return display, info.Backend, nil
}

func mineLegacyBlockInProcess(
	j *store.HeaderJournal,
	raw *store.RawBlockStore,
	paths *DataPaths,
	pool *mempool.Pool,
	ix *store.TxIndex,
	p chain.Params,
	net chain.Network,
	h160 [20]byte,
	ctx context.Context,
	preferGPU bool,
	maxTries uint64,
) (display string, payload []byte, info mining.DeviceInfo, err error) {
	tip, _, _ := activeChainFromJournal(j, raw, paths)
	next := tip + 1
	h80tip, err := j.ReadHeaderAt(tip)
	if err != nil {
		return "", nil, info, err
	}
	mtp, err := medianTimePastAfterPrev(j, tip)
	if err != nil {
		return "", nil, info, err
	}
	cur := blockTimeAboveMTP(mtp)
	blockTime := uint32(cur)
	bits, err := consensus.NextBlockBits(j, net, next, blockTime)
	if err != nil {
		return "", nil, info, err
	}
	pkScript := consensus.P2PKHPkScript(h160)
	var tipHdr [80]byte
	copy(tipHdr[:], h80tip)
	prevLE := pow.BlockHashLE(tipHdr[:])
	subsidy := consensus.BlockSubsidy(next, prevLE, net)
	extraTxs, mempoolFees := legacyBlockMempoolTxs(pool, ix, raw, paths)
	coin := consensus.BuildCoinbaseTx(next, subsidy+mempoolFees, pkScript)
	txs := make([]*wire.Tx, 0, 1+len(extraTxs))
	txs = append(txs, coin)
	txs = append(txs, extraTxs...)
	merkle := wire.BlockMerkleRoot(txs)
	var h80 [80]byte
	binary.LittleEndian.PutUint32(h80[0:4], consensus.ComputeBlockVersion(j, net, tip))
	copy(h80[4:36], prevLE[:])
	copy(h80[36:68], merkle[:])
	binary.LittleEndian.PutUint32(h80[68:72], blockTime)
	binary.LittleEndian.PutUint32(h80[72:76], bits)

	if p.RelaxedPoW {
		binary.LittleEndian.PutUint32(h80[76:80], 0)
		info = mining.DeviceInfo{Backend: "cpu", Name: "relaxed"}
	} else {
		nonce, ok, di := mining.Search(ctx, h80[:76], bits, preferGPU, maxTries)
		info = di
		if !ok {
			return "", nil, info, fmt.Errorf("exceeded maxtries (%d) mining block at height %d", maxTries, next)
		}
		binary.LittleEndian.PutUint32(h80[76:80], nonce)
	}
	var buf []byte
	buf = append(buf, h80[:]...)
	buf = append(buf, byte(len(txs)))
	for _, tx := range txs {
		txRaw, err := tx.Serialize()
		if err != nil {
			return "", nil, info, err
		}
		buf = append(buf, txRaw...)
	}
	return pow.BlockHashHex(h80[:]), buf, info, nil
}

func mineAuxPowBlockInProcess(
	j *store.HeaderJournal,
	raw *store.RawBlockStore,
	paths *DataPaths,
	pool *mempool.Pool,
	ix *store.TxIndex,
	p chain.Params,
	net chain.Network,
	h160 [20]byte,
	ctx context.Context,
	preferGPU bool,
	maxTries uint64,
) (display string, payload []byte, info mining.DeviceInfo, err error) {
	_ = p
	tip, _, _ := activeChainFromJournal(j, raw, paths)
	next := tip + 1
	h80tip, err := j.ReadHeaderAt(tip)
	if err != nil {
		return "", nil, info, err
	}
	pkScript := consensus.P2PKHPkScript(h160)
	prevLE := pow.BlockHashLE(h80tip)
	subsidy := consensus.BlockSubsidy(next, prevLE, net)
	extraTxs, mempoolFees := legacyBlockMempoolTxs(pool, ix, raw, paths)
	coin := consensus.BuildCoinbaseTx(next, subsidy+mempoolFees, pkScript)
	txs := make([]*wire.Tx, 0, 1+len(extraTxs))
	txs = append(txs, coin)
	txs = append(txs, extraTxs...)
	merkle := wire.BlockMerkleRoot(txs)
	mtp, err := medianTimePastAfterPrev(j, tip)
	if err != nil {
		return "", nil, info, err
	}
	cur := blockTimeAboveMTP(mtp)
	bits, err := consensus.NextBlockBits(j, net, next, uint32(cur))
	if err != nil {
		return "", nil, info, err
	}
	ver := consensus.ComputeBlockVersion(j, net, tip) | (1 << 8) // VERSION_AUXPOW
	var main80 [80]byte
	binary.LittleEndian.PutUint32(main80[0:4], uint32(ver))
	copy(main80[4:36], prevLE[:])
	copy(main80[36:68], merkle[:])
	binary.LittleEndian.PutUint32(main80[68:72], uint32(cur))
	binary.LittleEndian.PutUint32(main80[72:76], bits)
	binary.LittleEndian.PutUint32(main80[76:80], 0) // AuxPoW: child nonce stays 0

	aux, err := consensus.BuildSoloAuxPow(main80[:], uint32(cur))
	if err != nil {
		return "", nil, info, err
	}
	nonce, ok, di := mining.Search(ctx, aux.ParentHeader80[:76], bits, preferGPU, maxTries)
	info = di
	if !ok {
		return "", nil, info, fmt.Errorf("exceeded maxtries (%d) mining auxpow block at height %d", maxTries, next)
	}
	binary.LittleEndian.PutUint32(aux.ParentHeader80[76:80], nonce)
	aux.HashBlock = pow.BlockHashLE(aux.ParentHeader80[:])

	auxRaw, err := wire.SerializeAuxPow(aux)
	if err != nil {
		return "", nil, info, err
	}
	var buf bytes.Buffer
	_, _ = buf.Write(main80[:])
	_, _ = buf.Write(auxRaw)
	if err := wire.WriteCompactSize(&buf, uint64(len(txs))); err != nil {
		return "", nil, info, err
	}
	for _, tx := range txs {
		txRaw, err := tx.Serialize()
		if err != nil {
			return "", nil, info, err
		}
		_, _ = buf.Write(txRaw)
	}
	return pow.BlockHashHex(main80[:]), buf.Bytes(), info, nil
}
