// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package store

// utxoInlineScript is the largest scriptPubKey stored inline in the coin map.
// P2PKH (25), P2SH (23), P2PK compressed (35), P2WPKH (22), P2WSH/P2TR (34) all fit;
// only bare multisig / uncompressed P2PK spill to the pointer-backed side map.
const utxoInlineScript = 40

const (
	utxoCoinFlagCoinbase = 1 << 0
	utxoCoinFlagLongPk   = 1 << 1
	// utxoCoinFlagDirty: modified since the last chainstate flush (Core DIRTY).
	utxoCoinFlagDirty = 1 << 2
	// utxoCoinFlagFresh: known absent from the on-disk chainstate (Core FRESH); a
	// fresh coin that is spent before the next flush is simply dropped.
	utxoCoinFlagFresh = 1 << 3
	// utxoCoinFlagSpent: tombstone for a disk coin spent since the last flush.
	utxoCoinFlagSpent = 1 << 4
	// utxoCoinFlagDiskImage: a spent tombstone that still carries the exact
	// on-disk coin (value, height, coinbase, inline script) read with its full
	// record, so the flush undo needs no second Pebble read for it.
	utxoCoinFlagDiskImage = 1 << 5
)

// utxoCoin is the pointer-free in-map coin. The Go GC marks a map whose key and
// value carry no pointers as "noscan", so the working-set map never costs mark work.
// With the disk-backed chainstate this map holds only the dbcache working set
// (dirty deltas + read-through copies), not the whole UTXO set.
type utxoCoin struct {
	value  int64
	height int32
	flags  uint8
	pkLen  uint8
	pk     [utxoInlineScript]byte
}

func (c *utxoCoin) coinbase() bool { return c.flags&utxoCoinFlagCoinbase != 0 }
func (c *utxoCoin) longPk() bool   { return c.flags&utxoCoinFlagLongPk != 0 }
func (c *utxoCoin) dirty() bool    { return c.flags&utxoCoinFlagDirty != 0 }
func (c *utxoCoin) fresh() bool    { return c.flags&utxoCoinFlagFresh != 0 }
func (c *utxoCoin) spent() bool    { return c.flags&utxoCoinFlagSpent != 0 }

// setLocked stores e under k as a dirty coin (Core AddCoin). Caller holds u.mu for
// writing. possibleOverwrite=false (validated connect) marks the coin FRESH when the
// key is unknown to the working set; replay / rebuild paths pass true so a re-applied
// coin that already exists on disk is overwritten rather than assumed absent.
func (u *UtxoCache) setLocked(k [36]byte, e UtxoEntry) {
	u.setCoinLocked(k, e, false)
}

func (u *UtxoCache) setCoinLocked(k [36]byte, e UtxoEntry, possibleOverwrite bool) {
	if u.coins == nil {
		u.coins = make(map[[36]byte]utxoCoin)
	}
	prev, had := u.coins[k]
	c := utxoCoin{value: e.Value, height: int32(e.Height), flags: utxoCoinFlagDirty}
	if e.Coinbase {
		c.flags |= utxoCoinFlagCoinbase
	}
	if u.db != nil {
		if !possibleOverwrite && (!had || prev.fresh()) {
			c.flags |= utxoCoinFlagFresh
		}
		if !had || prev.spent() {
			u.count++
		}
	}
	if len(e.PkScript) <= utxoInlineScript {
		c.pkLen = uint8(len(e.PkScript))
		copy(c.pk[:], e.PkScript)
		if u.longPk != nil {
			delete(u.longPk, k)
		}
	} else {
		c.flags |= utxoCoinFlagLongPk
		if u.longPk == nil {
			u.longPk = make(map[[36]byte][]byte)
		}
		u.longPk[k] = append([]byte(nil), e.PkScript...)
	}
	u.coins[k] = c
}

// deleteLocked spends k (Core SpendCoin). Caller holds u.mu for writing.
func (u *UtxoCache) deleteLocked(k [36]byte) {
	c, ok := u.coins[k]
	if ok {
		if u.db == nil || c.fresh() {
			if c.longPk() && u.longPk != nil {
				delete(u.longPk, k)
			}
			delete(u.coins, k)
			if u.db != nil && !c.spent() {
				u.count--
			}
			return
		}
		if c.spent() {
			return
		}
		// A clean coin (read-through, prefetch, or just flushed) is an exact copy
		// of its disk record. A dirty non-fresh coin was overwritten in memory.
		t := utxoCoin{flags: utxoCoinFlagDirty | utxoCoinFlagSpent}
		if !c.dirty() && !c.longPk() {
			t = c
			t.flags = c.flags&utxoCoinFlagCoinbase | utxoCoinFlagDirty | utxoCoinFlagSpent | utxoCoinFlagDiskImage
		}
		if c.longPk() && u.longPk != nil {
			delete(u.longPk, k)
		}
		u.coins[k] = t
		u.count--
		return
	}
	if u.db == nil {
		return
	}
	// Not in the working set: tombstone only when the coin really is on disk, so
	// idempotent replays of already-applied blocks do not skew the coin count.
	if e, found, err := u.db.get(k); err == nil && found {
		u.coins[k] = diskImageTombstone(e)
		u.count--
	}
}

// diskImageTombstone is a spent marker for on-disk coin e, carrying e when its
// script fits inline.
func diskImageTombstone(e UtxoEntry) utxoCoin {
	t := utxoCoin{flags: utxoCoinFlagDirty | utxoCoinFlagSpent}
	if len(e.PkScript) > utxoInlineScript {
		return t
	}
	t.value = e.Value
	t.height = int32(e.Height)
	t.pkLen = uint8(len(e.PkScript))
	copy(t.pk[:], e.PkScript)
	t.flags |= utxoCoinFlagDiskImage
	if e.Coinbase {
		t.flags |= utxoCoinFlagCoinbase
	}
	return t
}

// pkScriptLocked returns the script for coin c at k, copied when copyOut is set,
// otherwise aliased into scratch (valid until the next call). Caller holds u.mu.
func (u *UtxoCache) pkScriptLocked(k [36]byte, c *utxoCoin, scratch *[utxoInlineScript]byte, copyOut bool) []byte {
	if c.longPk() {
		pk := u.longPk[k]
		if copyOut {
			return append([]byte(nil), pk...)
		}
		return pk
	}
	if c.pkLen == 0 {
		return nil
	}
	if copyOut {
		return append([]byte(nil), c.pk[:c.pkLen]...)
	}
	if scratch == nil {
		return append([]byte(nil), c.pk[:c.pkLen]...)
	}
	copy(scratch[:], c.pk[:c.pkLen])
	return scratch[:c.pkLen]
}

// entryLocked materialises a UtxoEntry (script copied). Caller holds u.mu.
func (u *UtxoCache) entryLocked(k [36]byte, c *utxoCoin) UtxoEntry {
	return UtxoEntry{
		Value:    c.value,
		Height:   int64(c.height),
		Coinbase: c.coinbase(),
		PkScript: u.pkScriptLocked(k, c, nil, true),
	}
}

// coinLocked resolves k through the working set, then the chainstate on disk
// (Core FetchCoin). A disk hit is cached as a clean entry so the spend that usually
// follows a validation lookup does not touch Pebble again. Caller holds u.mu for
// writing (the read-through insert mutates the map).
func (u *UtxoCache) coinLocked(k [36]byte) (utxoCoin, bool) {
	c, ok := u.coins[k]
	if ok {
		if c.spent() {
			return utxoCoin{}, false
		}
		return c, true
	}
	if u.db == nil {
		return utxoCoin{}, false
	}
	e, found, err := u.db.get(k)
	if err != nil || !found {
		return utxoCoin{}, false
	}
	c = utxoCoin{value: e.Value, height: int32(e.Height)}
	if e.Coinbase {
		c.flags |= utxoCoinFlagCoinbase
	}
	if len(e.PkScript) <= utxoInlineScript {
		c.pkLen = uint8(len(e.PkScript))
		copy(c.pk[:], e.PkScript)
	} else {
		c.flags |= utxoCoinFlagLongPk
		if u.longPk == nil {
			u.longPk = make(map[[36]byte][]byte)
		}
		// Copy: e.PkScript may alias a Pebble buffer that is released after get returns.
		u.longPk[k] = append([]byte(nil), e.PkScript...)
	}
	u.coins[k] = c
	return c, true
}

// peekCoinLocked resolves k without caching a disk hit. Caller holds u.mu (read is
// enough). Used by RPC/wallet lookups that must not grow the working set.
func (u *UtxoCache) peekCoinLocked(k [36]byte) (UtxoEntry, bool) {
	c, ok := u.coins[k]
	if ok {
		if c.spent() {
			return UtxoEntry{}, false
		}
		return u.entryLocked(k, &c), true
	}
	if u.db == nil {
		return UtxoEntry{}, false
	}
	e, found, err := u.db.get(k)
	if err != nil || !found {
		return UtxoEntry{}, false
	}
	return e, true
}

// getLocked looks up k (working set, then disk; disk hits are not cached). Caller holds u.mu.
func (u *UtxoCache) getLocked(k [36]byte) (UtxoEntry, bool) {
	return u.peekCoinLocked(k)
}

// rangeLocked visits every unspent coin of the working set. e.PkScript aliases a
// scratch buffer and is valid only inside fn; copy it to retain. fn returns false to
// stop (returns false). Caller holds u.mu.
func (u *UtxoCache) rangeLocked(fn func(k [36]byte, e UtxoEntry) bool) bool {
	var scratch [utxoInlineScript]byte
	for k, c := range u.coins {
		if c.spent() {
			continue
		}
		e := UtxoEntry{
			Value:    c.value,
			Height:   int64(c.height),
			Coinbase: c.coinbase(),
			PkScript: u.pkScriptLocked(k, &c, &scratch, false),
		}
		if !fn(k, e) {
			return false
		}
	}
	return true
}

// forEachCoin visits every unspent coin (working set + disk) as one consistent view.
// It manages locking itself: the working set is visited under the read lock, together
// with taking a Pebble snapshot iterator and noting which disk keys the working set
// overrides (dirty non-fresh coins, i.e. tombstones and overwrites). The disk part is
// then streamed without holding u.mu, so a multi-minute wallet or RPC scan never
// stalls ConnectBlock or the dashboard. e.PkScript is valid only inside fn.
func (u *UtxoCache) forEachCoin(fn func(k [36]byte, e UtxoEntry) bool) {
	u.mu.RLock()
	if u.db == nil {
		u.rangeLocked(fn)
		u.mu.RUnlock()
		return
	}
	var scratch [utxoInlineScript]byte
	var override map[[36]byte]struct{}
	for k, c := range u.coins {
		if !c.dirty() {
			continue // clean read-through copy: the disk record is identical
		}
		if !c.fresh() {
			// Tombstone or overwrite of a disk coin: the disk record must be skipped.
			if override == nil {
				override = make(map[[36]byte]struct{})
			}
			override[k] = struct{}{}
		}
		if c.spent() {
			continue
		}
		e := UtxoEntry{
			Value:    c.value,
			Height:   int64(c.height),
			Coinbase: c.coinbase(),
			PkScript: u.pkScriptLocked(k, &c, &scratch, false),
		}
		if !fn(k, e) {
			u.mu.RUnlock()
			return
		}
	}
	it, err := u.db.iter()
	u.mu.RUnlock()
	if err != nil {
		return
	}
	defer it.it.Close()
	for it.it.First(); it.it.Valid(); it.it.Next() {
		kb := it.it.Key()
		if len(kb) != 37 {
			continue
		}
		var k [36]byte
		copy(k[:], kb[1:])
		if _, skip := override[k]; skip {
			continue // spent or rewritten in the working set; already handled above
		}
		e, ok := decodeUtxoCoinValue(it.it.Value())
		if !ok {
			continue
		}
		if !fn(k, e) {
			return
		}
	}
}

// resetLocked drops every coin, on disk too. Caller holds u.mu.
func (u *UtxoCache) resetLocked() {
	u.coins = make(map[[36]byte]utxoCoin)
	u.longPk = nil
	u.count = 0
	if u.db != nil {
		_ = u.db.wipe()
	}
}

// utxoCoinMapBytesPerEntry is the coarse per-coin map cost used by the budget trim.
// Intentionally above the theoretical swiss-table size so maybeFlush trips before
// live heap (which also holds Pebble, write-behind, and locators) blows past
// process_ram_mb. Under-counting here let an 8 GiB host climb to ~20 GiB RSS.
func utxoCoinMapBytesPerEntry() int64 {
	return 192
}

// approxMemoryBytesLocked estimates the working-set RAM. Caller holds u.mu.
func (u *UtxoCache) approxMemoryBytesLocked() int64 {
	n := len(u.coins)
	if n == 0 {
		return 0
	}
	per := utxoCoinMapBytesPerEntry()
	total := int64(n) * per
	for _, pk := range u.longPk {
		total += 36 + 24 + int64(len(pk))
	}
	return total
}

// newUtxoCoinMap pre-sizes the coin map for n entries.
func newUtxoCoinMap(n uint64) map[[36]byte]utxoCoin {
	if n > 1<<31 {
		n = 1 << 31
	}
	return make(map[[36]byte]utxoCoin, int(n))
}
