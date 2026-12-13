// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package node

import (
	"context"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"dogego/applog"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/store"
	"dogego/wallet"
	"dogego/wire"
)

const (
	// txBroadcastFastInterval is how often a wallet send is announced again
	// while it is still only local. Core retries an initial broadcast; a peer
	// that aborts in under a second must not be the last attempt.
	txBroadcastFastInterval = 15 * time.Second
	txBroadcastSlowInterval = 2 * time.Minute
	txBroadcastFastWindow   = 10 * time.Minute
	txBroadcastMinPeers     = 2
	txBroadcastTick         = 2 * time.Second
)

// walletBroadcastKeep is set once the keeper exists so a UTXO load that finishes
// later can queue restored wallet sends. Stop can race the assignment.
var walletBroadcastKeep atomic.Value // *txBroadcastKeeper

func setWalletBroadcastKeep(k *txBroadcastKeeper) {
	if k != nil {
		walletBroadcastKeep.Store(k)
	}
}

func currentWalletBroadcastKeep() *txBroadcastKeeper {
	k, _ := walletBroadcastKeep.Load().(*txBroadcastKeeper)
	return k
}

// txBroadcastKeeper keeps announcing locally submitted transactions until a
// peer fetches one or the transaction leaves the mempool. If the relay peer
// disconnects first, the next live peer is announced to. When no relay peer
// is up, it asks the outbound dialer to replace them.
type txBroadcastKeeper struct {
	mu       sync.Mutex
	items    map[string]*txBroadcastItem
	wake     chan struct{}
	now      func() time.Time
	pool     *mempool.Pool
	relay    func([]byte) error
	peers    func() []string
	dial     func()
	lastDial time.Time
}

type txBroadcastItem struct {
	raw       []byte
	announced map[string]time.Time
	fastUntil time.Time
}

func newTxBroadcastKeeper(pool *mempool.Pool, relay func([]byte) error, peers func() []string, dial func()) *txBroadcastKeeper {
	return &txBroadcastKeeper{
		items: make(map[string]*txBroadcastItem),
		wake:  make(chan struct{}, 1),
		pool:  pool,
		relay: relay,
		peers: peers,
		dial:  dial,
	}
}

func (k *txBroadcastKeeper) clock() time.Time {
	if k != nil && k.now != nil {
		return k.now()
	}
	return time.Now()
}

// NoteLocal remembers a wallet or RPC send. Repeating the same txid does not
// reset the announcement schedule.
func (k *txBroadcastKeeper) NoteLocal(raw []byte) {
	if k == nil || len(raw) == 0 {
		return
	}
	tx, err := wire.DeserializeTx(raw)
	if err != nil {
		return
	}
	txid := mempool.TxIDDisplayHex(tx.TxHash())
	k.mu.Lock()
	if _, ok := k.items[txid]; ok {
		k.mu.Unlock()
		return
	}
	k.items[txid] = &txBroadcastItem{
		raw:       append([]byte(nil), raw...),
		announced: make(map[string]time.Time),
		fastUntil: k.clock().Add(txBroadcastFastWindow),
	}
	k.mu.Unlock()
	applog.Line("mempool", "wallet tx "+txid+" queued for broadcast until a peer fetches it")
	k.Wake()
}

// NoteFetched stops rebroadcast once a peer has taken the transaction (getdata).
func (k *txBroadcastKeeper) NoteFetched(txid string) {
	if k == nil || txid == "" {
		return
	}
	k.mu.Lock()
	_, ok := k.items[txid]
	if ok {
		delete(k.items, txid)
	}
	k.mu.Unlock()
	if ok {
		applog.Line("mempool", "wallet tx "+txid+" delivered to a peer (getdata)")
	}
}

// HasPending reports whether a local send is still waiting to be fetched.
func (k *txBroadcastKeeper) HasPending() bool {
	if k == nil {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.items) > 0
}

func (k *txBroadcastKeeper) Wake() {
	if k == nil {
		return
	}
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

func (k *txBroadcastKeeper) Run(ctx context.Context) {
	if k == nil {
		return
	}
	for {
		wait := time.Hour
		if k.HasPending() {
			wait = txBroadcastTick
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-k.wake:
			timer.Stop()
			k.tick()
		case <-timer.C:
			k.tick()
		}
	}
}

func (k *txBroadcastKeeper) tick() {
	if k == nil {
		return
	}
	k.mu.Lock()
	if len(k.items) == 0 {
		k.mu.Unlock()
		return
	}
	type snap struct {
		txid string
		raw  []byte
		item *txBroadcastItem
	}
	pending := make([]snap, 0, len(k.items))
	for txid, it := range k.items {
		pending = append(pending, snap{txid: txid, raw: it.raw, item: it})
	}
	k.mu.Unlock()

	live := []string(nil)
	if k.peers != nil {
		live = k.peers()
	}
	liveSet := make(map[string]struct{}, len(live))
	for _, addr := range live {
		liveSet[addr] = struct{}{}
	}
	now := k.clock()
	dial := len(live) < txBroadcastMinPeers
	var due []snap
	var dropped []string

	k.mu.Lock()
	for _, s := range pending {
		it := k.items[s.txid]
		if it == nil {
			continue
		}
		if k.pool != nil && !k.pool.ContainsTxID(s.txid) {
			delete(k.items, s.txid)
			applog.Line("mempool", "wallet tx "+s.txid+" left the mempool; broadcast stopped")
			continue
		}
		for addr := range it.announced {
			if _, ok := liveSet[addr]; ok {
				continue
			}
			delete(it.announced, addr)
			dropped = append(dropped, "wallet tx "+s.txid+": relay peer "+addr+" dropped before getdata; announcing again")
		}
		interval := txBroadcastFastInterval
		if !now.Before(it.fastUntil) {
			interval = txBroadcastSlowInterval
		}
		need := false
		if len(live) == 0 {
			need = false
		} else {
			for _, addr := range live {
				last, ok := it.announced[addr]
				if !ok || now.Sub(last) >= interval {
					need = true
					break
				}
			}
		}
		if need {
			due = append(due, snap{txid: s.txid, raw: it.raw})
		}
	}
	k.mu.Unlock()

	for _, line := range dropped {
		applog.Line("mempool", line)
	}
	if dial && k.dial != nil {
		if now.Sub(k.lastDial) > 30*time.Second {
			k.lastDial = now
			applog.Line("mempool", "wallet tx broadcast: fewer than 2 relay peers, dialing")
		}
		k.dial()
	}
	for _, s := range due {
		if k.relay != nil {
			_ = k.relay(s.raw)
		}
		k.mu.Lock()
		if it := k.items[s.txid]; it != nil {
			for _, addr := range live {
				it.announced[addr] = now
			}
		}
		k.mu.Unlock()
		applog.Line("mempool", fmt.Sprintf("wallet tx %s announced to %d relay peer(s)", s.txid, len(live)))
	}
}

// walletOwnedMempoolRaws returns mempool transactions this wallet created:
// remembered sends, plus anything that spends a wallet script still in the UTXO set.
func walletOwnedMempoolRaws(pool *mempool.Pool, disk *wallet.Disk, utxo consensus.UtxoOutpointSource) [][]byte {
	if pool == nil || disk == nil {
		return nil
	}
	remembered := disk.ListRememberedTxHex()
	scripts := make(map[string]struct{})
	for _, s := range disk.SpendScripts() {
		if len(s) == 0 {
			continue
		}
		scripts[hex.EncodeToString(s)] = struct{}{}
	}
	var out [][]byte
	for _, raw := range pool.RawBlobs() {
		tx, err := wire.DeserializeTx(raw)
		if err != nil {
			continue
		}
		txid := mempool.TxIDDisplayHex(tx.TxHash())
		if _, ok := remembered[txid]; ok {
			out = append(out, raw)
			continue
		}
		if utxo == nil || len(scripts) == 0 {
			continue
		}
		for _, in := range tx.Vin {
			_, pk, ok := utxo.UnspentOutpoint(in.PrevHash, in.PrevIdx)
			if !ok {
				continue
			}
			if _, mine := scripts[hex.EncodeToString(pk)]; mine {
				out = append(out, raw)
				break
			}
		}
	}
	return out
}

// seedWalletBroadcasts queues restored wallet sends once the mempool and UTXO
// cache are both available. A nil keeper is a no-op so this can run before the
// broadcast loop is constructed.
func seedWalletBroadcasts(pool *mempool.Pool, disk *wallet.Disk, utxo *store.UtxoCache) {
	k := currentWalletBroadcastKeep()
	if k == nil {
		return
	}
	var src consensus.UtxoOutpointSource
	if utxo != nil {
		src = utxo
	}
	for _, raw := range walletOwnedMempoolRaws(pool, disk, src) {
		k.NoteLocal(raw)
	}
}

func (pm *PeerMgr) SetTxBroadcast(k *txBroadcastKeeper) {
	if pm == nil {
		return
	}
	pm.mu.Lock()
	pm.txKeep = k
	pm.mu.Unlock()
}

func (pm *PeerMgr) txBroadcastKeeper() *txBroadcastKeeper {
	if pm == nil {
		return nil
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.txKeep
}

func (pm *PeerMgr) NoteLocalTxServed(txid string) {
	if k := pm.txBroadcastKeeper(); k != nil {
		k.NoteFetched(txid)
	}
}

// txRelayPeerAddrs lists connected peers that accept transaction invs, including the primary.
func (pm *PeerMgr) txRelayPeerAddrs() []string {
	if pm == nil {
		return nil
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	out := make([]string, 0, len(pm.sessions))
	for addr, l := range pm.sessions {
		if l == nil || l.mw == nil {
			continue
		}
		if l.peer != nil && !l.peer.RelayTxes {
			continue
		}
		out = append(out, addr)
	}
	return out
}

func (pm *PeerMgr) txBroadcastNeedsPeers() bool {
	k := pm.txBroadcastKeeper()
	if k == nil || !k.HasPending() {
		return false
	}
	return len(pm.txRelayPeerAddrs()) < txBroadcastMinPeers
}

// nudgeOutbound starts one outbound dial round if another is not already running.
func (pm *PeerMgr) nudgeOutbound(ctx context.Context) {
	if pm == nil {
		return
	}
	pm.mu.Lock()
	if pm.outboundDialing {
		pm.mu.Unlock()
		return
	}
	pm.outboundDialing = true
	pm.mu.Unlock()
	go func() {
		defer func() {
			pm.mu.Lock()
			pm.outboundDialing = false
			pm.mu.Unlock()
		}()
		pm.tryDialMore(ctx)
	}()
}
