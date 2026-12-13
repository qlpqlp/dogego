// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"dogego/wire"
)

// UtxoEntry is one unspent output tracked at the chain tip (Core CCoinsView subset).
type UtxoEntry struct {
	Value    int64
	PkScript []byte
	Height   int64
	Coinbase bool // Core CCoins::fCoinBase for the creating transaction
}

// UtxoCache maintains the UTXO set for connected blocks up to TipHeight.
// It is updated after successful ConnectBlock validation, not from headers alone.
//
// Two modes share one API:
//   - in-memory (NewUtxoCache): every coin lives in coins; used by unit tests and
//     as the placeholder before the chainstate is opened;
//   - disk-backed (OpenUtxoCache): coins is the dbcache working set and the full
//     set lives in a Pebble chainstate (see utxocache_db.go).
type UtxoCache struct {
	mu        sync.RWMutex
	tipHeight int64
	// coins is pointer-free (see utxoCoin) so the GC never scans the chainstate map.
	coins map[[36]byte]utxoCoin
	// longPk holds the rare scriptPubKeys longer than utxoInlineScript bytes.
	longPk map[[36]byte][]byte
	// db is the on-disk chainstate (nil = in-memory only).
	db *utxoDB
	// budget is the dbcache working-set limit in bytes (0 = never auto-flush).
	budget int64
	// count is the logical number of unspent coins (disk + working set); disk mode only.
	count int64
	// bulkReplay > 0 defers per-block budget flushes during RewindTipAndReplay /
	// RebuildFromChain so a soft rewind finishes in minutes (Core-like) instead of
	// flushing a multi-million dirty set after every few blocks.
	bulkReplay int
	// bulkReplayFlushEvery forces a NoSync spill every N applied heights while bulk.
	bulkReplayFlushEvery int64
	// lastFlushAt is when the last flush committed (zero until the first one).
	lastFlushAt time.Time
	// blockUndo holds the coins each recent connected block spent, oldest first.
	blockUndo      []utxoBlockUndo
	blockUndoFloor atomic.Int64

	// pubTip/pubCount/pubMem mirror tipHeight, Count() and the working-set size
	// for lock-free readers. A chainstate flush can hold mu for many seconds;
	// the dashboard, RPC and wallet must never queue behind it just to show the
	// tip height. They are refreshed by unlock() (and before each flush), so
	// readers observe the last committed state exactly as a blocked RLock would.
	pubTip   atomic.Int64
	pubCount atomic.Int64
	pubMem   atomic.Int64
	pubOK    atomic.Bool
}

// NewUtxoCache returns an empty in-memory UTXO cache.
func NewUtxoCache() *UtxoCache {
	u := &UtxoCache{tipHeight: -1, coins: make(map[[36]byte]utxoCoin)}
	u.publishLocked()
	return u
}

// lock takes the write lock. Every mutation goes through lock/unlock so the
// published counters stay in step with the guarded state.
func (u *UtxoCache) lock() { u.mu.Lock() }

// unlock publishes the committed tip/count/working-set and releases the write lock.
func (u *UtxoCache) unlock() {
	u.publishLocked()
	u.mu.Unlock()
}

// publishLocked copies the guarded counters into the atomics. Caller holds u.mu.
func (u *UtxoCache) publishLocked() {
	u.pubTip.Store(u.tipHeight)
	if u.db != nil {
		c := u.count
		if c < 0 {
			c = 0
		}
		u.pubCount.Store(c)
	} else {
		u.pubCount.Store(int64(len(u.coins)))
	}
	u.pubMem.Store(u.approxMemoryBytesLocked())
	u.pubOK.Store(true)
}

// AdoptStateFrom atomically installs a loaded snapshot into this cache while
// preserving the receiver pointer held by RPC, wallet, mempool, and node workers.
// The source is emptied and must not be used as the active cache afterward.
func (u *UtxoCache) AdoptStateFrom(src *UtxoCache) {
	if u == nil || src == nil || u == src {
		return
	}
	src.lock()
	tip := src.tipHeight
	coins := src.coins
	longPk := src.longPk
	db := src.db
	budget := src.budget
	count := src.count
	src.tipHeight = -1
	src.coins = make(map[[36]byte]utxoCoin)
	src.longPk = nil
	src.db = nil
	src.count = 0
	src.unlock() // republishes the now-empty state for lock-free readers
	if coins == nil {
		coins = make(map[[36]byte]utxoCoin)
	}
	u.lock()
	old := u.db
	u.tipHeight = tip
	u.coins = coins
	u.longPk = longPk
	u.db = db
	if u.budget <= 0 {
		u.budget = budget
	}
	u.count = count
	u.unlock()
	if old != nil && old != db {
		_ = old.close()
	}
}

// TipHeight is the height of the last applied block (-1 if empty).
func (u *UtxoCache) TipHeight() int64 {
	if u == nil {
		return -1
	}
	if u.pubOK.Load() {
		return u.pubTip.Load()
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.tipHeight
}

// SetTipHeightForTest sets chainActive height without applying blocks (unit tests only).
func (u *UtxoCache) SetTipHeightForTest(h int64) {
	if u == nil {
		return
	}
	u.lock()
	u.tipHeight = h
	u.unlock()
}

// AddUtxoForTest inserts one coin (unit tests only).
func (u *UtxoCache) AddUtxoForTest(outpoint [36]byte, e UtxoEntry) {
	if u == nil {
		return
	}
	u.lock()
	u.setLocked(outpoint, e)
	u.unlock()
}

// RestoreMissingOutpoint re-inserts a coin that vanished from chainstate after an
// interrupted flush (auto-repair). Marks dirty so the next flush persists it.
// possibleOverwrite=true: the key may still exist as a spent tombstone in RAM.
func (u *UtxoCache) RestoreMissingOutpoint(prevHash [32]byte, vout uint32, e UtxoEntry) {
	if u == nil {
		return
	}
	u.lock()
	u.setCoinLocked(outpointKey(prevHash, vout), e, true)
	u.unlock()
}

// RemoveSpentOutpoint deletes an outpoint that a block on the active chain has
// already spent. Outpoints are unique, so such a coin cannot be in the UTXO
// set; finding one means an earlier repair resurrected it. Returns true when
// the coin was present and is now spent.
func (u *UtxoCache) RemoveSpentOutpoint(prevHash [32]byte, vout uint32) bool {
	if u == nil {
		return false
	}
	k := outpointKey(prevHash, vout)
	u.lock()
	defer u.unlock()
	if c, ok := u.coins[k]; ok {
		if c.spent() {
			return false
		}
		u.deleteLocked(k)
		return true
	}
	if u.db == nil {
		return false
	}
	if _, found, err := u.db.get(k); err != nil || !found {
		return false
	}
	u.deleteLocked(k)
	return true
}

// Count returns the number of unspent outputs in the UTXO set (disk + working set).
func (u *UtxoCache) Count() int {
	if u == nil {
		return 0
	}
	if u.pubOK.Load() {
		return int(u.pubCount.Load())
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	if u.db != nil {
		if u.count < 0 {
			return 0
		}
		return int(u.count)
	}
	return len(u.coins)
}

// ApproxMemoryBytes estimates in-RAM UTXO working-set size (map overhead + keys + scripts).
// Used for Core-style -dbcache flush budgeting; intentionally coarse.
func (u *UtxoCache) ApproxMemoryBytes() int64 {
	if u == nil {
		return 0
	}
	if u.pubOK.Load() {
		return u.pubMem.Load()
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.approxMemoryBytesLocked()
}

// Reset clears the cache (after header reorg before replay).
func (u *UtxoCache) Reset() {
	if u == nil {
		return
	}
	u.lock()
	u.tipHeight = -1
	u.resetLocked()
	u.unlock()
}

// Lookup returns a UTXO entry by display txid (RPC byte order) and vout.
func (u *UtxoCache) Lookup(rpcTxid string, vout uint32) (UtxoEntry, bool) {
	if u == nil {
		return UtxoEntry{}, false
	}
	var prev [32]byte
	if err := decodeDisplayTxid(rpcTxid, &prev); err != nil {
		return UtxoEntry{}, false
	}
	return u.LookupOutpoint(prev, vout)
}

// LookupOutpoint returns a UTXO by prevout hash and index.
func (u *UtxoCache) LookupOutpoint(prevHash [32]byte, vout uint32) (UtxoEntry, bool) {
	if u == nil {
		return UtxoEntry{}, false
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.getLocked(outpointKey(prevHash, vout))
}

// OutpointUnspent reports whether chainstate still holds the prevout.
// A database error is returned so callers do not treat a failed read as a spend.
func (u *UtxoCache) OutpointUnspent(prevHash [32]byte, vout uint32) (bool, error) {
	if u == nil {
		return false, fmt.Errorf("utxo: nil cache")
	}
	k := outpointKey(prevHash, vout)
	u.mu.RLock()
	defer u.mu.RUnlock()
	if c, ok := u.coins[k]; ok {
		return !c.spent(), nil
	}
	if u.db == nil {
		return false, nil
	}
	_, found, err := u.db.get(k)
	if err != nil {
		return false, err
	}
	return found, nil
}

// UnspentHeight returns the height that created an unspent output (for sequence locks when txindex lags).
// Falls through to chainstate Pebble when the coin is not in the working set: memory-only
// lookups caused false "missing funding height" stalls and unnecessary soft rewinds.
func (u *UtxoCache) UnspentHeight(prevHash [32]byte, vout uint32) (int64, bool) {
	if u == nil {
		return 0, false
	}
	k := outpointKey(prevHash, vout)
	u.mu.RLock()
	e, ok := u.peekCoinLocked(k)
	db := u.db
	u.mu.RUnlock()
	if ok {
		return e.Height, true
	}
	if db == nil {
		return 0, false
	}
	meta, found, err := db.getMeta(k)
	if err != nil || !found {
		return 0, false
	}
	return meta.Height, true
}

// ApplyBlock updates the UTXO set after block consensus checks at height.
// height must equal TipHeight+1 unless the cache is empty (genesis at 0).
func (u *UtxoCache) ApplyBlock(pb *wire.ParsedBlock, height int64) error {
	if u == nil || pb == nil {
		return nil
	}
	if height < 0 {
		return fmt.Errorf("utxo cache: negative height")
	}
	u.lock()
	defer u.unlock()
	if u.tipHeight >= 0 && height <= u.tipHeight {
		return nil
	}
	if u.tipHeight >= 0 && height != u.tipHeight+1 {
		return fmt.Errorf("utxo cache: height %d not sequential (tip %d)", height, u.tipHeight)
	}
	for _, tx := range pb.Txs {
		u.applyTxLocked(tx, height, false)
	}
	u.tipHeight = height
	return u.maybeFlushLocked()
}

// ApplyBlockRaw updates the cache from a serialized block payload without retaining all txs.
func (u *UtxoCache) ApplyBlockRaw(raw []byte, height int64) error {
	return u.applyBlockRaw(raw, height, false)
}

// applyBlockRaw is ApplyBlockRaw with Core's possible_overwrite switch: replay and
// rebuild paths re-apply blocks whose coins may already be on disk.
func (u *UtxoCache) applyBlockRaw(raw []byte, height int64, possibleOverwrite bool) error {
	if u == nil || len(raw) == 0 {
		return nil
	}
	if height < 0 {
		return fmt.Errorf("utxo cache: negative height")
	}
	u.lock()
	defer u.unlock()
	if u.tipHeight >= 0 && height <= u.tipHeight {
		return nil
	}
	if u.tipHeight >= 0 && height != u.tipHeight+1 {
		return fmt.Errorf("utxo cache: height %d not sequential (tip %d)", height, u.tipHeight)
	}
	if err := wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
		u.applyTxLocked(tx, height, possibleOverwrite)
		return nil
	}); err != nil {
		return err
	}
	u.tipHeight = height
	return u.maybeFlushLocked()
}

// ApplyParsedTxs updates the cache from transactions already decoded by ConnectBlock.
func (u *UtxoCache) ApplyParsedTxs(txs []*wire.Tx, height int64) error {
	return u.applyParsedTxs(txs, height, nil)
}

// ApplyParsedTxsPrefetched is ApplyParsedTxs after PrefetchOutpoints.
// Those coins are staged clean under the same lock as the spend, so each input
// is not read from the chainstate a second time. They are not marked dirty:
// a later trim can still drop any that this block does not spend.
func (u *UtxoCache) ApplyParsedTxsPrefetched(txs []*wire.Tx, height int64, pre map[[36]byte]UtxoEntry) error {
	return u.applyParsedTxs(txs, height, pre)
}

func (u *UtxoCache) applyParsedTxs(txs []*wire.Tx, height int64, pre map[[36]byte]UtxoEntry) error {
	if u == nil || len(txs) == 0 {
		return nil
	}
	if height < 0 {
		return fmt.Errorf("utxo cache: negative height")
	}
	u.lock()
	defer u.unlock()
	if u.tipHeight >= 0 && height <= u.tipHeight {
		return nil
	}
	if u.tipHeight >= 0 && height != u.tipHeight+1 {
		return fmt.Errorf("utxo cache: height %d not sequential (tip %d)", height, u.tipHeight)
	}
	u.stagePrefetchedLocked(pre)
	var spent map[[36]byte]UtxoEntry
	var created [][36]byte
	overwrote := false
	if u.recordBlockUndo(height) {
		spent = make(map[[36]byte]UtxoEntry)
	}
	for _, tx := range txs {
		if tx == nil {
			continue
		}
		if spent != nil {
			u.captureSpentLocked(tx, spent)
			created = appendCreatedKeys(tx, created)
			if !overwrote && isCoinbaseTx(tx) {
				overwrote = u.overwritesUnspentLocked(tx)
			}
		}
		u.applyTxLocked(tx, height, false)
	}
	if spent != nil {
		if overwrote {
			created = nil
		}
		u.storeBlockUndoLocked(height, spent, created)
	}
	u.tipHeight = height
	return u.maybeFlushLocked()
}

func (u *UtxoCache) applyTxLocked(tx *wire.Tx, height int64, possibleOverwrite bool) {
	coinbase := isCoinbaseTx(tx)
	if !coinbase {
		for i := range tx.Vin {
			in := &tx.Vin[i]
			if isNullOutpoint(in) {
				continue
			}
			u.deleteLocked(outpointKey(in.PrevHash, in.PrevIdx))
		}
	}
	h := tx.TxHash()
	for oi := range tx.Vout {
		o := &tx.Vout[oi]
		u.setCoinLocked(outpointKey(h, uint32(oi)), UtxoEntry{
			Value:    o.Value,
			PkScript: o.PkScript,
			Height:   height,
			Coinbase: coinbase,
		}, possibleOverwrite)
	}
}

// UnspentEntry returns full coin metadata for ConnectBlock (Core AccessCoins).
// Disk hits are pulled into the working set because the spend normally follows.
func (u *UtxoCache) UnspentEntry(prevHash [32]byte, vout uint32) (height int64, coinbase bool, value int64, pkScript []byte, ok bool) {
	if u == nil {
		return 0, false, 0, nil, false
	}
	k := outpointKey(prevHash, vout)
	u.mu.RLock()
	c, found := u.coins[k]
	if found && !c.spent() {
		pk := u.pkScriptLocked(k, &c, nil, true)
		u.mu.RUnlock()
		return int64(c.height), c.coinbase(), c.value, pk, true
	}
	disk := u.db != nil && !found
	u.mu.RUnlock()
	if !disk {
		return 0, false, 0, nil, false
	}
	u.lock()
	c, found = u.coinLocked(k)
	if !found {
		u.unlock()
		return 0, false, 0, nil, false
	}
	pk := u.pkScriptLocked(k, &c, nil, true)
	u.unlock()
	return int64(c.height), c.coinbase(), c.value, pk, true
}

// SerializedHash returns Core-compatible hash_serialized when the cache is non-empty.
// Prefer SerializedHashAtTip when the journal tip hash is available.
func (u *UtxoCache) SerializedHash() string {
	if u == nil {
		return "0000000000000000000000000000000000000000000000000000000000000000"
	}
	return u.SerializedHashLE([32]byte{})
}

// Stats returns aggregate counts for gettxoutsetinfo-style RPC.
func (u *UtxoCache) Stats() (txouts int, totalKoinu int64, bytesSerialized int64) {
	if u == nil {
		return 0, 0, 0
	}
	u.forEachCoin(func(_ [36]byte, e UtxoEntry) bool {
		txouts++
		totalKoinu += e.Value
		bytesSerialized += int64(36 + 8 + 4 + len(e.PkScript))
		return true
	})
	return txouts, totalKoinu, bytesSerialized
}

// CatchUpFromChain applies blocks from max(0, tip+1) through toHeight without clearing existing state.
func (u *UtxoCache) CatchUpFromChain(j *HeaderJournal, raw *RawBlockStore, toHeight int64) error {
	if u == nil || j == nil || raw == nil {
		return fmt.Errorf("utxo catch-up: missing stores")
	}
	from := int64(0)
	if u.TipHeight() >= 0 {
		from = u.TipHeight() + 1
	}
	if from > toHeight {
		return nil
	}
	return u.applyRange(j, raw, from, toHeight)
}

// RebuildFromChain replays ApplyBlock for heights [fromHeight, toHeight] inclusive (resets first).
func (u *UtxoCache) RebuildFromChain(j *HeaderJournal, raw *RawBlockStore, fromHeight, toHeight int64) error {
	if u == nil || j == nil || raw == nil {
		return fmt.Errorf("utxo rebuild: missing stores")
	}
	if fromHeight < 0 || toHeight < fromHeight {
		return fmt.Errorf("utxo rebuild: invalid range %d..%d", fromHeight, toHeight)
	}
	u.Reset()
	return u.applyRange(j, raw, fromHeight, toHeight)
}

func (u *UtxoCache) applyRange(j *HeaderJournal, raw *RawBlockStore, fromHeight, toHeight int64) error {
	return u.applyRangeProgress(j, raw, fromHeight, toHeight, nil)
}

// RebuildFromChainFast is RebuildFromChain under bulk replay (deferred flushes).
func (u *UtxoCache) RebuildFromChainFast(j *HeaderJournal, raw *RawBlockStore, fromHeight, toHeight int64) error {
	if u == nil {
		return fmt.Errorf("utxo rebuild: nil cache")
	}
	u.BeginBulkReplay()
	defer func() { _ = u.EndBulkReplay() }()
	return u.RebuildFromChain(j, raw, fromHeight, toHeight)
}

// UnspentOutpoint implements consensus.UtxoOutpointSource.
func (u *UtxoCache) UnspentOutpoint(prevHash [32]byte, vout uint32) (value int64, pkScript []byte, ok bool) {
	_, _, value, pkScript, ok = u.UnspentEntry(prevHash, vout)
	return value, pkScript, ok
}

// UtxoOutpointKey is the chainstate key for a prevout (hash LE || vout).
func UtxoOutpointKey(hash [32]byte, idx uint32) [36]byte {
	return outpointKey(hash, idx)
}

func outpointKey(hash [32]byte, idx uint32) [36]byte {
	var k [36]byte
	copy(k[:32], hash[:])
	binary.LittleEndian.PutUint32(k[32:], idx)
	return k
}

func decodeDisplayTxid(display string, out *[32]byte) error {
	b, err := hex.DecodeString(display)
	if err != nil || len(b) != 32 {
		return fmt.Errorf("decode txid: want 64 hex chars")
	}
	for i := 0; i < 32; i++ {
		out[i] = b[31-i]
	}
	return nil
}

func isNullOutpoint(in *wire.TxIn) bool {
	var z [32]byte
	return in.PrevHash == z && in.PrevIdx == 0xffffffff
}

func isCoinbaseTx(tx *wire.Tx) bool {
	return len(tx.Vin) == 1 && isNullOutpoint(&tx.Vin[0])
}
