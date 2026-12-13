// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package node

import (
	"encoding/json"
	"fmt"
	"strings"

	"dogego/extensions"
	"dogego/mempool"
	"dogego/rpc"
	"dogego/store"
)

// extensionLinkedAddressLabelPrefix is used only when a caller does not supply a label.
// The extension host normally passes the calling extension's name and id.
const extensionLinkedAddressLabelPrefix = "Extension"

type extensionWalletRPC struct {
	chainName              string
	j                      *store.HeaderJournal
	pool                   *mempool.Pool
	paths                  *rpc.DataPaths
	raw                    *store.RawBlockStore
	txIndex                *store.TxIndex
	relayTx                func([]byte) error
	allowUnverifiedMempool bool
}

func (b *extensionWalletRPC) WalletUnlocked() bool {
	return b != nil && b.paths != nil && b.paths.WalletIsUnlocked != nil && b.paths.WalletIsUnlocked()
}

// ProvisionNewAddress unlocks the node wallet with the user's passphrase, creates one
// new receive address, labels it for the extension, and returns only that address's WIF.
// It never exports an existing key. dumpprivkey stays forbidden on the extension RPC allowlist.
func (b *extensionWalletRPC) ProvisionNewAddress(passphrase, label string) (string, string, error) {
	passphrase = strings.TrimSpace(passphrase)
	if passphrase == "" {
		return "", "", fmt.Errorf("wallet passphrase required")
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = extensionLinkedAddressLabelPrefix
	}
	if b == nil || b.paths == nil {
		return "", "", fmt.Errorf("wallet not configured")
	}
	wasUnlocked := b.WalletUnlocked()
	if !wasUnlocked {
		passJSON, err := json.Marshal(passphrase)
		if err != nil {
			return "", "", err
		}
		timeout, _ := json.Marshal(30)
		if _, err := b.Call("walletpassphrase", []json.RawMessage{passJSON, timeout}); err != nil {
			return "", "", fmt.Errorf("could not unlock wallet: %w", err)
		}
		defer func() { _, _ = b.Call("walletlock", nil) }()
	}
	labelJSON, err := json.Marshal(label)
	if err != nil {
		return "", "", err
	}
	addrRaw, err := b.Call("getnewaddress", []json.RawMessage{labelJSON})
	if err != nil {
		return "", "", err
	}
	addr := strings.TrimSpace(fmt.Sprint(addrRaw))
	if addr == "" || addr == "<nil>" {
		return "", "", fmt.Errorf("getnewaddress returned no address")
	}
	addrJSON, err := json.Marshal(addr)
	if err != nil {
		return "", "", err
	}
	if _, err := b.Call("setlabel", []json.RawMessage{addrJSON, labelJSON}); err != nil {
		return "", "", fmt.Errorf("setlabel: %w", err)
	}
	wifRaw, err := b.Call("dumpprivkey", []json.RawMessage{addrJSON})
	if err != nil {
		return "", "", fmt.Errorf("new address key: %w", err)
	}
	wif := strings.TrimSpace(fmt.Sprint(wifRaw))
	if wif == "" || wif == "<nil>" {
		return "", "", fmt.Errorf("new address key was empty")
	}
	return addr, wif, nil
}

func (b *extensionWalletRPC) Call(method string, params []json.RawMessage) (interface{}, error) {
	if b == nil || b.paths == nil {
		return nil, fmt.Errorf("wallet not configured")
	}
	resp := rpc.Dispatch(
		b.chainName, b.j, b.pool, b.paths, b.raw, b.txIndex,
		b.relayTx, b.allowUnverifiedMempool,
		method, params, json.RawMessage(`1`),
	)
	return rpc.ParseDispatchResponse(resp)
}

func newExtensionWalletRPC(
	chainName string,
	j *store.HeaderJournal,
	pool *mempool.Pool,
	paths *rpc.DataPaths,
	raw *store.RawBlockStore,
	txIndex *store.TxIndex,
	relayTx func([]byte) error,
	allowUnverifiedMempool bool,
) extensions.WalletRPCCaller {
	return &extensionWalletRPC{
		chainName:              chainName,
		j:                      j,
		pool:                   pool,
		paths:                  paths,
		raw:                    raw,
		txIndex:                txIndex,
		relayTx:                relayTx,
		allowUnverifiedMempool: allowUnverifiedMempool,
	}
}

func wireExtensionWalletRPC(
	extMgr *extensions.Manager,
	chainName string,
	j *store.HeaderJournal,
	pool *mempool.Pool,
	paths *rpc.DataPaths,
	raw *store.RawBlockStore,
	txIndex *store.TxIndex,
	relayTx func([]byte) error,
	allowUnverifiedMempool bool,
) {
	if extMgr == nil {
		return
	}
	extMgr.SetWalletRPC(newExtensionWalletRPC(chainName, j, pool, paths, raw, txIndex, relayTx, allowUnverifiedMempool))
}
