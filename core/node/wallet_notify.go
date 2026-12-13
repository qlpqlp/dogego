// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"fmt"
	"strings"
	"sync"

	"dogego/consensus"
	"dogego/mempool"
	"dogego/wallet"
	"dogego/wire"
)

// Wallet event balloons match Dogecoin Core: nothing during initial block download,
// one notice per transaction, and a separate notice when the coinbase pays this wallet.
var walletEventNotify struct {
	mu      sync.Mutex
	onCoins func(amount string)
	onBlock func(amount string)
	seen    map[string]struct{}
	seenOrd []string
}

// SetWalletEventNotify registers desktop balloons for incoming doge and a mined block.
// Nil callbacks disable that notice. Safe to call before the tray is visible.
func SetWalletEventNotify(onCoins, onBlock func(amount string)) {
	walletEventNotify.mu.Lock()
	walletEventNotify.onCoins = onCoins
	walletEventNotify.onBlock = onBlock
	walletEventNotify.mu.Unlock()
}

func walletNotifyLive(bs *BlockStoreCtx, height int64) bool {
	if bs == nil || bs.Journal == nil {
		return false
	}
	tip, err := bs.Journal.TipHeight()
	if err != nil || tip < 0 {
		return false
	}
	if height >= 0 && tip-height > 1 {
		return false
	}
	if bs.Utxo != nil {
		u := bs.Utxo.TipHeight()
		if u >= 0 && tip-u > 2 {
			return false
		}
	}
	return true
}

func watchWalletMempool(bs *BlockStoreCtx, pool *mempool.Pool, disk *wallet.Disk) {
	if pool == nil || disk == nil {
		return
	}
	pool.AppendOnAdd(func(raw []byte) {
		if !walletNotifyLive(bs, -1) {
			return
		}
		tx, err := wire.DeserializeTx(raw)
		if err != nil || tx == nil || consensus.IsCoinbaseTx(tx) {
			return
		}
		received, _ := walletTxCredit(disk, tx)
		if received <= 0 {
			return
		}
		id := mempool.TxIDDisplayHex(tx.TxHash())
		if !walletNotifyOnce(id) {
			return
		}
		fireWalletCoins(received)
	})
}

func notifyWalletBlock(bs *BlockStoreCtx, disk *wallet.Disk, raw []byte, height int64) {
	if disk == nil || len(raw) < 81 || !walletNotifyLive(bs, height) {
		return
	}
	_ = wire.ForEachBlockTx(raw, func(i uint32, tx *wire.Tx) error {
		if tx == nil {
			return nil
		}
		received, mined := walletTxCredit(disk, tx)
		id := mempool.TxIDDisplayHex(tx.TxHash())
		if mined > 0 && i == 0 && consensus.IsCoinbaseTx(tx) {
			if walletNotifyOnce(id) {
				fireWalletBlock(mined)
			}
			return nil
		}
		if received > 0 && walletNotifyOnce(id) {
			fireWalletCoins(received)
		}
		return nil
	})
}

func walletTxCredit(disk *wallet.Disk, tx *wire.Tx) (received, mined int64) {
	if disk == nil || tx == nil {
		return 0, 0
	}
	scripts := make(map[string]struct{})
	for _, pk := range disk.TrackedScripts() {
		if len(pk) > 0 {
			scripts[string(pk)] = struct{}{}
		}
	}
	if len(scripts) == 0 {
		return 0, 0
	}
	if consensus.IsCoinbaseTx(tx) {
		for _, out := range tx.Vout {
			if _, ok := scripts[string(out.PkScript)]; ok {
				mined += out.Value
			}
		}
		return 0, mined
	}
	for _, in := range tx.Vin {
		if consensus.IsNullOutpoint(&in) {
			continue
		}
		if _, ok := disk.OwnedCoinByOutpoint(in.PrevHash, in.PrevIdx); ok {
			return 0, 0
		}
	}
	for _, out := range tx.Vout {
		if _, ok := scripts[string(out.PkScript)]; ok {
			received += out.Value
		}
	}
	return received, 0
}

func walletNotifyOnce(txid string) bool {
	txid = strings.TrimSpace(txid)
	if txid == "" {
		return false
	}
	walletEventNotify.mu.Lock()
	defer walletEventNotify.mu.Unlock()
	if walletEventNotify.seen == nil {
		walletEventNotify.seen = make(map[string]struct{})
	}
	if _, ok := walletEventNotify.seen[txid]; ok {
		return false
	}
	walletEventNotify.seen[txid] = struct{}{}
	walletEventNotify.seenOrd = append(walletEventNotify.seenOrd, txid)
	if len(walletEventNotify.seenOrd) > 512 {
		drop := walletEventNotify.seenOrd[0]
		walletEventNotify.seenOrd = walletEventNotify.seenOrd[1:]
		delete(walletEventNotify.seen, drop)
	}
	return true
}

func fireWalletCoins(koinu int64) {
	if koinu <= 0 {
		return
	}
	walletEventNotify.mu.Lock()
	fn := walletEventNotify.onCoins
	walletEventNotify.mu.Unlock()
	if fn != nil {
		fn(formatNotifyDOGE(koinu))
	}
}

func fireWalletBlock(koinu int64) {
	if koinu <= 0 {
		return
	}
	walletEventNotify.mu.Lock()
	fn := walletEventNotify.onBlock
	walletEventNotify.mu.Unlock()
	if fn != nil {
		fn(formatNotifyDOGE(koinu))
	}
}

func formatNotifyDOGE(koinu int64) string {
	if koinu < 0 {
		koinu = -koinu
	}
	whole := koinu / 100_000_000
	frac := koinu % 100_000_000
	s := fmt.Sprintf("%d.%08d", whole, frac)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if !strings.Contains(s, ".") {
		s += ".00"
	} else if i := strings.IndexByte(s, '.'); len(s)-i-1 < 2 {
		s += strings.Repeat("0", 2-(len(s)-i-1))
	}
	neg := false
	num := s
	if strings.HasPrefix(num, "-") {
		neg = true
		num = num[1:]
	}
	dot := strings.IndexByte(num, '.')
	intPart, fracPart := num, ""
	if dot >= 0 {
		intPart, fracPart = num[:dot], num[dot:]
	}
	var grouped []byte
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			grouped = append(grouped, ',')
		}
		grouped = append(grouped, byte(c))
	}
	out := string(grouped) + fracPart + " DOGE"
	if neg {
		return "-" + out
	}
	return out
}
