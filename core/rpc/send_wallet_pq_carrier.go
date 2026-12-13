// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package rpc

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"dogego/applog"
	"dogego/chain"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/pqcrypto"
	"dogego/store"
	"dogego/wire"
)

// rpcWalletPqCarrierSendEnabled reports whether wallet sends should publish TX_C + TX_R.
func rpcWalletPqCarrierSendEnabled(paths *DataPaths) bool {
	if paths != nil && paths.WalletPqCarrierEnabled != nil && paths.WalletPqCarrierEnabled() {
		return true
	}
	return rpcWalletPqCommitmentsEnabled(paths)
}

func walletShouldUsePQCarrier(paths *DataPaths, outputs map[string]float64, extraFundOpts map[string]interface{}) bool {
	if len(outputs) != 1 {
		return false
	}
	if !rpcWalletPqCarrierSendEnabled(paths) {
		return false
	}
	if paths == nil || paths.WalletPQCarrierKeyMaterial == nil {
		return false
	}
	opts := cloneSendFundOptions(extraFundOpts)
	if v, ok := opts["skip_pq_commitment"].(bool); ok && v {
		return false
	}
	if extraFundOpts != nil {
		if _, ok := extraFundOpts["pqcommit"]; ok {
			return false
		}
	}
	return true
}

type walletPQCarrierSendResult struct {
	TxcTxid string
	TxrTxid string
	TxcHex  string
	TxrHex  string
	Tag     string
}

func walletBroadcastPQCarrierPayment(
	chainName string,
	paths *DataPaths,
	j HeaderJournal,
	pool *mempool.Pool,
	txIndex *store.TxIndex,
	raw *store.RawBlockStore,
	outputs map[string]float64,
	relayTx func([]byte) error,
	allowUnverified bool,
	net chain.Network,
	errPrefix string,
	extraFundOpts map[string]interface{},
) (*walletPQCarrierSendResult, int, string) {
	fundOpts := cloneSendFundOptions(extraFundOpts)
	if fundOpts == nil {
		fundOpts = map[string]interface{}{}
	}
	tag := consensus.PQTagFalcon
	if fundOpts != nil {
		if t, ok := fundOpts["pq_tag"].(string); ok && strings.TrimSpace(t) != "" {
			tag = strings.TrimSpace(strings.ToUpper(t))
		}
	}
	fundOpts["skip_pq_commitment"] = true
	txBase, code, msg := fundPQCarrierTxBase(chainName, paths, j, raw, txIndex, outputs, errPrefix, fundOpts, tag)
	if code != 0 {
		return nil, code, msg
	}
	scheme, err := pqcrypto.ByOPReturnTag(tag)
	if err != nil {
		return nil, -8, errPrefix + ": unknown pq_tag"
	}
	_, pk, sk, err := paths.WalletPQCarrierKeyMaterial(tag)
	if err != nil {
		return nil, -1, errPrefix + ": " + err.Error()
	}
	inputIdx := 0
	pkScript, err := rpcResolvePQAuthorizedScript(paths, txIndex, raw, txBase, inputIdx)
	if err != nil {
		return nil, -8, errPrefix + ": " + err.Error()
	}
	plan, err := consensus.BuildPQCarrierTransactions(txBase, scheme, pk, sk, inputIdx, pkScript, wire.SigHashAll, consensus.PQCarrierMinOutputKoinu())
	if err != nil {
		return nil, -8, errPrefix + ": " + err.Error()
	}
	if err := applyPQCarrierRevealFee(plan.TXR, plan.PartTotal, paths, fundOpts); err != nil {
		return nil, -8, errPrefix + ": " + err.Error()
	}
	txcUnsigned, err := serializeTxHex(plan.TXC)
	if err != nil {
		return nil, -1, errPrefix + ": " + err.Error()
	}
	txcHex, code, msg := walletSignRawHex(chainName, paths, txcUnsigned)
	if code != 0 {
		return nil, code, errPrefix + " tx_c: " + msg
	}
	signedTXC, _ := wire.DeserializeTx(mustDecodeHex(txcHex))
	consensus.RefreshPQCarrierTXRPrevouts(signedTXC, plan.TXR)
	txrHex, err := serializeTxHex(plan.TXR)
	if err != nil {
		return nil, -1, errPrefix + " tx_r: " + err.Error()
	}
	txcParam, _ := json.Marshal(txcHex)
	txcRes, code, msg := execSendRawTransaction(pool, txIndex, raw, j, paths, []json.RawMessage{txcParam}, relayTx, allowUnverified, net)
	if code != 0 {
		return nil, code, errPrefix + " broadcast tx_c: " + msg
	}
	txrParam, _ := json.Marshal(txrHex)
	_, code, msg = execSendRawTransaction(pool, txIndex, raw, j, paths, []json.RawMessage{txrParam}, relayTx, allowUnverified, net)
	if code != 0 {
		txcID, _ := txcRes.(string)
		applog.Line("wallet", fmt.Sprintf("reveal rejected after tx_c %s: %s", txcID, msg))
		applog.Debug("wallet", "tx_r hex "+txrHex)
		hold := pqCarrierHoldDOGE(plan.OPReturnTag)
		return &walletPQCarrierSendResult{
			TxcTxid: txcID,
			TxcHex:  txcHex,
			TxrHex:  txrHex,
			Tag:     plan.OPReturnTag,
		}, code, fmt.Sprintf("%s: the proof reveal was rejected after payment %s was accepted (%s). %.0f DOGE stays in the proof outputs until the reveal is broadcast.", errPrefix, txcID, msg, hold)
	}
	txcID, _ := txcRes.(string)
	txrTx, _ := wire.DeserializeTx(mustDecodeHex(txrHex))
	txrID := mempool.TxIDDisplayHex(txrTx.TxHash())
	walletRecordTxHex(paths, txcID, txcHex)
	walletRecordTxHex(paths, txrID, txrHex)
	return &walletPQCarrierSendResult{
		TxcTxid: txcID,
		TxrTxid: txrID,
		TxcHex:  txcHex,
		TxrHex:  txrHex,
		Tag:     plan.OPReturnTag,
	}, 0, ""
}

// fundPQCarrierTxBase funds the payment plus a sender output large enough for the
// carrier coins. That sender output is moved to vout 0 so the recipient amount stays whole.
func fundPQCarrierTxBase(
	chainName string,
	paths *DataPaths,
	j HeaderJournal,
	raw *store.RawBlockStore,
	txIndex *store.TxIndex,
	outputs map[string]float64,
	errPrefix string,
	extra map[string]interface{},
	tag string,
) (*wire.Tx, int, string) {
	scheme, err := pqcrypto.ByOPReturnTag(tag)
	if err != nil {
		return nil, -8, errPrefix + ": unknown pq_tag"
	}
	cost := consensus.PQCarrierMinOutputKoinu() * int64(scheme.PartTotal())
	extraFee := consensus.FeeForSize(pqFundFeePerKB(paths, extra), consensus.PQCarrierAppendedBytes(scheme.PartTotal()))
	reserve := cost + consensus.PQCarrierPayerKeepKoinu() + extraFee
	changeAddr := strings.TrimSpace(rpcWalletDefaultChangeAddress(paths))
	if changeAddr == "" {
		return nil, -1, errPrefix + ": no change address for the post-quantum proof"
	}
	if _, clash := outputs[changeAddr]; clash && paths != nil && paths.WalletNewChangeAddress != nil {
		if alt, aerr := paths.WalletNewChangeAddress(); aerr == nil {
			alt = strings.TrimSpace(alt)
			if alt != "" && alt != changeAddr {
				changeAddr = alt
			}
		}
	}
	if _, clash := outputs[changeAddr]; clash {
		return nil, -8, errPrefix + ": post-quantum proof needs a change address that is not the recipient"
	}
	opts := cloneSendFundOptions(extra)
	if opts == nil {
		opts = map[string]interface{}{}
	}
	opts["pq_payer_reserve_koinu"] = reserve
	opts["pq_payer_address"] = changeAddr
	fundedHex, code, msg := walletFundUnsignedPayment(chainName, paths, j, raw, txIndex, outputs, errPrefix, opts)
	if code != 0 {
		if code == -6 {
			return nil, code, fmt.Sprintf("%s: not enough coins to pay the full amount and hold the post-quantum proof (%.2f DOGE is reserved from your balance and returns except a 0.01 DOGE reveal fee)", errPrefix, float64(reserve)/1e8)
		}
		return nil, code, msg
	}
	tx, err := wire.DeserializeTx(mustDecodeHex(fundedHex))
	if err != nil {
		return nil, -8, errPrefix + ": decode funded tx"
	}
	net, err := chain.ParseNetwork(chainName)
	if err != nil {
		return nil, -8, errPrefix + ": " + err.Error()
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return nil, -8, errPrefix + ": " + err.Error()
	}
	payer, err := changeScriptPubKey(changeAddr, p)
	if err != nil {
		return nil, -8, errPrefix + ": " + err.Error()
	}
	if err := consensus.PlacePQCarrierPayerFirst(tx, payer, cost+extraFee); err != nil {
		return nil, -6, errPrefix + ": " + err.Error()
	}
	// The proof outputs are added after coin selection. Take their miner fee from the
	// sender output so the fee rate still covers the larger transaction.
	if extraFee > 0 {
		if tx.Vout[0].Value <= extraFee {
			return nil, -6, errPrefix + ": sender output cannot cover the post-quantum fee"
		}
		tx.Vout[0].Value -= extraFee
	}
	walletCommitChangeAddress(paths, changeAddr)
	return tx, 0, ""
}

// pqCarrierSendFallback reports a proof-hold or funding failure that should not
// block the payment. Unknown tags, change-address clashes, build errors, and
// incomplete signs stay errors. The payment is then sent without the proof.
func pqCarrierSendFallback(code int, msg string) bool {
	if code != -6 && code != -8 {
		return false
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "unknown pq_tag") || strings.Contains(lower, "change address that is not") {
		return false
	}
	funding := strings.Contains(lower, "not enough") ||
		strings.Contains(lower, "insufficient") ||
		strings.Contains(lower, "cannot cover") ||
		strings.Contains(lower, "hold the post-quantum")
	if !funding {
		return false
	}
	return strings.Contains(lower, "post-quantum") || strings.Contains(lower, "pq carrier") || strings.Contains(lower, "proof")
}

func pqTagFromFundOpts(opts map[string]interface{}) string {
	if opts != nil {
		if t, ok := opts["pq_tag"].(string); ok && strings.TrimSpace(t) != "" {
			return strings.TrimSpace(strings.ToUpper(t))
		}
	}
	return consensus.PQTagFalcon
}

func pqCarrierHoldDOGE(tag string) float64 {
	parts := 2
	if scheme, err := pqcrypto.ByOPReturnTag(tag); err == nil && scheme.PartTotal() > 0 {
		parts = scheme.PartTotal()
	}
	return float64(consensus.PQCarrierMinOutputKoinu()) / 1e8 * float64(parts)
}

func pqCarrierSkippedNote(tag string) string {
	hold := pqCarrierHoldDOGE(tag)
	return fmt.Sprintf("Sent without the post-quantum proof. The proof sets about %.0f DOGE aside and returns it, minus 0.01 DOGE, and this balance cannot hold that. The payment itself was sent.", hold)
}

func notePQCarrierSkipped(tag string) string {
	note := pqCarrierSkippedNote(tag)
	applog.Line("wallet", note)
	return note
}

// applyPQCarrierRevealFee raises the reveal fee to the wallet rate and this
// node's mempool floor. The size does not change when the change output value changes.
func applyPQCarrierRevealFee(txr *wire.Tx, partTotal int, paths *DataPaths, fundOpts map[string]interface{}) error {
	if txr == nil {
		return fmt.Errorf("missing reveal")
	}
	if partTotal < 1 {
		partTotal = len(txr.Vin)
	}
	rate := pqFundFeePerKB(paths, fundOpts)
	if local := localMinRelayFeeFromPaths(paths); local > rate {
		rate = local
	}
	fee := consensus.PQCarrierRevealFeeKoinuFor(len(txr.SerializeForHash()), rate)
	in := consensus.PQCarrierMinOutputKoinu() * int64(partTotal)
	return consensus.SetPQCarrierRevealFee(txr, in, fee)
}

func pqFundFeePerKB(paths *DataPaths, opts map[string]interface{}) uint64 {
	if opts != nil {
		switch v := opts["fee_rate"].(type) {
		case float64:
			if v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
				return uint64(math.Round(v * 1e8))
			}
		case int:
			if v > 0 {
				return uint64(v)
			}
		case int64:
			if v > 0 {
				return uint64(v)
			}
		}
	}
	if k := rpcWalletPayTxFeeKoinuPerKB(paths); k > 0 {
		return k
	}
	return consensus.MinRelayTxFeePerKB()
}

func int64FromFundOpt(v interface{}) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	default:
		return 0
	}
}

func appendPayerReserveOutput(chainName, txHex, addr string, koinu int64) (string, error) {
	if koinu <= 0 {
		return txHex, nil
	}
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", fmt.Errorf("post-quantum proof needs a change address")
	}
	net, err := chain.ParseNetwork(chainName)
	if err != nil {
		return "", err
	}
	p, err := chain.ParamsFor(net)
	if err != nil {
		return "", err
	}
	pk, err := changeScriptPubKey(addr, p)
	if err != nil {
		return "", err
	}
	tx, err := wire.DeserializeTx(mustDecodeHex(txHex))
	if err != nil {
		return "", fmt.Errorf("decode unsigned tx")
	}
	tx.Vout = append(tx.Vout, wire.TxOut{Value: koinu, PkScript: pk})
	b, err := tx.Serialize()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
