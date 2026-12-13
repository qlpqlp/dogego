package node

import (
	"context"
	"fmt"
	"time"

	"dogego/applog"
	"dogego/pow"
	"dogego/store"
	"dogego/wire"
)

// spentSweepDepth covers the blocks connected since the inputs-unavailable
// repair could restore coins the active chain had already spent (about 2 days).
const spentSweepDepth = 2880

// sweepSpentCoinsInRange deletes chainstate coins that a connected block in
// [from, to] spends. Outpoints are unique (BIP30), so any such coin is a stale
// resurrection, never a real UTXO.
//
// The sweep is repair work and must never compete with ConnectBlock: it waits
// while stored bodies are ahead of chainActive, and checks inputs with shared
// reads only. Holding blockConnectMu and the cache write lock for every input's
// disk read kept chainActive ~17 blocks behind the tip for 90 minutes on an
// 8 GiB host, with mempool admission queued on the same lock.
func sweepSpentCoinsInRange(ctx context.Context, bs *BlockStoreCtx, from, to int64) (removed int, scanned int64) {
	if bs == nil || bs.Utxo == nil || bs.Journal == nil || bs.Raw == nil {
		return 0, 0
	}
	if from < 1 {
		from = 1
	}
	for h := from; h <= to; h++ {
		if !sweepYieldToConnect(ctx, bs) {
			return removed, scanned
		}
		n, ok := sweepSpentCoinsAt(bs, h)
		if !ok {
			continue
		}
		removed += n
		scanned++
	}
	return removed, scanned
}

const sweepConnectYieldPoll = time.Second

// sweepYieldToConnect blocks while connect has stored bodies to apply. false
// means ctx ended.
func sweepYieldToConnect(ctx context.Context, bs *BlockStoreCtx) bool {
	for {
		if ctx != nil && ctx.Err() != nil {
			return false
		}
		if ConnectCatchUpLag(bs, bs.Utxo) == 0 {
			return true
		}
		if ctx == nil {
			time.Sleep(sweepConnectYieldPoll)
			continue
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(sweepConnectYieldPoll):
		}
	}
}

func sweepSpentCoinsAt(bs *BlockStoreCtx, h int64) (int, bool) {
	if h > bs.Utxo.TipHeight() {
		return 0, false
	}
	h80, err := bs.Journal.ReadHeaderAt(h)
	if err != nil {
		return 0, false
	}
	hashLE := pow.BlockHashLE(h80)
	raw, err := bs.Raw.Get(hashLE)
	if err != nil {
		return 0, false
	}
	txs, err := wire.ParseBlockTxs(raw)
	if err != nil {
		return 0, false
	}
	type outpoint struct {
		hash [32]byte
		idx  uint32
	}
	var stale []outpoint
	for ti := range txs {
		if ti == 0 {
			continue
		}
		for i := range txs[ti].Vin {
			in := &txs[ti].Vin[i]
			if live, err := bs.Utxo.OutpointUnspent(in.PrevHash, in.PrevIdx); err == nil && live {
				stale = append(stale, outpoint{in.PrevHash, in.PrevIdx})
			}
		}
	}
	if len(stale) == 0 {
		return 0, true
	}
	// Re-check under the connect lock: a reorg between the reads above and
	// here may have disconnected h, and then the coin is unspent for real.
	blockConnectMu.Lock()
	defer blockConnectMu.Unlock()
	if h > bs.Utxo.TipHeight() {
		return 0, false
	}
	if now80, err := bs.Journal.ReadHeaderAt(h); err != nil || pow.BlockHashLE(now80) != hashLE {
		return 0, false
	}
	n := 0
	for _, op := range stale {
		if bs.Utxo.RemoveSpentOutpoint(op.hash, op.idx) {
			n++
			applog.Line("utxo", fmt.Sprintf("spent-coin sweep: removed %x:%d (spent at height %d)", reverse32(op.hash), op.idx, h))
		}
	}
	return n, true
}

// startSpentCoinSweep runs one sweep per process once chainActive is near the
// header tip, then flushes so the cleanup is durable.
func startSpentCoinSweep(ctx context.Context, bs *BlockStoreCtx, utxo *store.UtxoCache) {
	if bs == nil || utxo == nil {
		return
	}
	go func() {
		for {
			timer := time.NewTimer(30 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if utxo.TipHeight() < 0 || ConnectCatchUpLag(bs, utxo) > 64 {
				continue
			}
			break
		}
		tip := utxo.TipHeight()
		start := time.Now()
		removed, scanned := sweepSpentCoinsInRange(ctx, bs, tip-spentSweepDepth+1, tip)
		if removed > 0 && utxo.DiskBacked() {
			_ = utxo.Flush()
		}
		applog.Line("utxo", fmt.Sprintf("spent-coin sweep: %d block(s) through %d, removed %d stale coin(s) in %s", scanned, tip, removed, time.Since(start).Round(time.Second)))
	}()
}

func reverse32(b [32]byte) [32]byte {
	for i, j := 0, 31; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return b
}
