/*
 * Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
 *
 * SPDX-License-Identifier: MIT
 * See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.
 */
package rpc

import (
	"fmt"

	"dogego/store"
	"dogego/wire"
)

// rpcResolvePQAuthorizedScript returns the BIP scriptCode for PQ sighash:
// the prevout scriptPubKey of TX_BASE.vin[inputIdx] (authorized input).
func rpcResolvePQAuthorizedScript(
	paths *DataPaths,
	ix *store.TxIndex,
	raw *store.RawBlockStore,
	tx *wire.Tx,
	inputIdx int,
) ([]byte, error) {
	if tx == nil {
		return nil, fmt.Errorf("missing transaction")
	}
	if inputIdx < 0 || inputIdx >= len(tx.Vin) {
		return nil, fmt.Errorf("input_index %d out of range (vin=%d)", inputIdx, len(tx.Vin))
	}
	in := tx.Vin[inputIdx]
	e, ok := walletPrevoutEntry(paths, ix, raw, in.PrevHash, in.PrevIdx)
	if !ok || len(e.PkScript) == 0 {
		return nil, fmt.Errorf("cannot resolve prevout script for vin[%d] (need UTXO set or txindex)", inputIdx)
	}
	return append([]byte(nil), e.PkScript...), nil
}
