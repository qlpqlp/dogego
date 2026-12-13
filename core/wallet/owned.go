// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT

package wallet

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"sort"
	"strconv"

	"dogego/chain"
	"dogego/consensus"
	"dogego/mempool"
	"dogego/store"
	"dogego/wallet/txdb"
	"dogego/wire"
)

// OwnedCoin is one unspent output tracked directly by the wallet.
type OwnedCoin struct {
	TxID        string
	Vout        uint32
	Value       int64
	PkScript    []byte
	Address     string
	BlockHeight int64
}

type ownedCoinJSON struct {
	TxID        string `json:"txid"`
	Vout        uint32 `json:"vout"`
	Value       int64  `json:"value"`
	ScriptHex   string `json:"script_hex"`
	Address     string `json:"address,omitempty"`
	BlockHeight int64  `json:"block_height"`
}

// OwnedBlockUndo is retained in memory for normal live reorg disconnects.
// Restart recovery deliberately falls back to an explicit rescan.
type OwnedBlockUndo struct {
	Spent   map[[36]byte]OwnedCoin
	Created [][36]byte
}

func cloneOwnedCoins(src map[[36]byte]OwnedCoin) map[[36]byte]OwnedCoin {
	out := make(map[[36]byte]OwnedCoin, len(src))
	for k, c := range src {
		c.PkScript = append([]byte(nil), c.PkScript...)
		out[k] = c
	}
	return out
}

func (w *Disk) loadOwnedCoins(rows []ownedCoinJSON) {
	w.ownedCoins = make(map[[36]byte]OwnedCoin, len(rows))
	w.ownedUndo = make(map[int64]OwnedBlockUndo)
	for _, r := range rows {
		var hash [32]byte
		if consensus.DecodeDisplayTxid(r.TxID, &hash) != nil {
			continue
		}
		script, err := hex.DecodeString(r.ScriptHex)
		if err != nil {
			continue
		}
		w.ownedCoins[walletOutpointKey(hash, r.Vout)] = OwnedCoin{
			TxID: r.TxID, Vout: r.Vout, Value: r.Value, PkScript: script,
			Address: r.Address, BlockHeight: r.BlockHeight,
		}
	}
}

func (w *Disk) ownedCoinsToDiskLocked() []ownedCoinJSON {
	if len(w.ownedCoins) == 0 {
		return nil
	}
	out := make([]ownedCoinJSON, 0, len(w.ownedCoins))
	for _, c := range w.ownedCoins {
		out = append(out, ownedCoinJSON{
			TxID: c.TxID, Vout: c.Vout, Value: c.Value,
			ScriptHex: hex.EncodeToString(c.PkScript), Address: c.Address,
			BlockHeight: c.BlockHeight,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TxID == out[j].TxID {
			return out[i].Vout < out[j].Vout
		}
		return out[i].TxID < out[j].TxID
	})
	return out
}

// SeedOwnedCoinsFromUtxoRows merges chainstate wallet coins into the owned index
// and records that the index has been checked against chainstate. A wallet that
// predates the owned index has a history cursor at tip and no owned_coins, so the
// block scan never revisits the blocks that created its coins.
// Coins already in the index are kept; a coin spent after the chainstate walk is
// removed by the next DropOwnedMissingFromChainstate.
func (w *Disk) SeedOwnedCoinsFromUtxoRows(rows []store.UtxoDumpRow) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ownedCoins == nil {
		w.ownedCoins = make(map[[36]byte]OwnedCoin, len(rows))
	}
	for _, r := range rows {
		var hash [32]byte
		if consensus.DecodeDisplayTxid(r.TxID, &hash) != nil {
			continue
		}
		key := walletOutpointKey(hash, r.Vout)
		if _, ok := w.ownedCoins[key]; ok {
			continue
		}
		w.ownedCoins[key] = OwnedCoin{
			TxID: r.TxID, Vout: r.Vout, Value: r.Value,
			PkScript: append([]byte(nil), r.PkScript...), BlockHeight: r.Height,
		}
	}
	// A coin found near the end of an imported seed's lookahead means that
	// wallet went further; the addresses past it need another walk.
	w.ownedSeeded = !w.ensureImportedLookaheadLocked()
	return w.saveLocked()
}

// rowAddressLookup reports addresses that appear in rows.
func rowAddressLookup(rows []ScannedTx) func(string) bool {
	seen := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r.Address != "" {
			seen[r.Address] = struct{}{}
		}
	}
	return func(addr string) bool {
		_, ok := seen[addr]
		return ok
	}
}

// ownedIndexSeedGen is bumped when an older build could leave the owned index
// wrong while still marked seeded. Gen 2: a header rewind after a restart had no
// in-memory undo and emptied the whole index, then never walked chainstate again.
// Gen 3: that rewind looked for wallet sends only in wallet.json rows (history
// lives in wallet.db), and the unverified-history reset emptied the index, so
// both kept the seeded mark with coins missing.
const ownedIndexSeedGen = 3

func ownedSeedCurrent(df diskFile) bool {
	return df.OwnedIndexSeeded && df.OwnedIndexSeedGen >= ownedIndexSeedGen
}

// RecheckOwnedAgainstChainstate asks the background chainstate coin walk to run
// again. A user rescan re-reads stored blocks one by one and can take hours on a
// busy node; the walk finds every unspent coin of the tracked scripts in one pass.
func (w *Disk) RecheckOwnedAgainstChainstate() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.ownedSeeded {
		return nil
	}
	w.ownedSeeded = false
	return w.saveLocked()
}

// addOwnedHeldByChainstate adds to owned the coins the owned index already
// holds that chainstate still has unspent. A rescan rebuilds only what its
// range and stored history show, so a coin the chainstate walk found below the
// rescan start would otherwise be dropped from the balance.
func (w *Disk) addOwnedHeldByChainstate(owned map[[36]byte]walletCoin) (map[[36]byte]walletCoin, error) {
	utxo := w.chainstateView()
	if w == nil || utxo == nil {
		return owned, nil
	}
	tip := utxo.TipHeight()
	if tip < 0 {
		return owned, nil
	}
	type cand struct {
		key  [36]byte
		coin OwnedCoin
	}
	w.mu.Lock()
	var cands []cand
	for k, c := range w.ownedCoins {
		if _, ok := owned[k]; ok {
			continue
		}
		if c.BlockHeight < 0 || c.BlockHeight > tip {
			continue
		}
		cands = append(cands, cand{key: k, coin: c})
	}
	w.mu.Unlock()
	for _, c := range cands {
		var hash [32]byte
		copy(hash[:], c.key[:32])
		live, err := utxo.OutpointUnspent(hash, binary.LittleEndian.Uint32(c.key[32:]))
		if err != nil {
			return owned, err
		}
		if !live {
			continue
		}
		if owned == nil {
			owned = make(map[[36]byte]walletCoin, len(cands))
		}
		owned[c.key] = walletCoin{
			value:  c.coin.Value,
			script: append([]byte(nil), c.coin.PkScript...),
			addr:   c.coin.Address,
			height: c.coin.BlockHeight,
		}
	}
	return owned, nil
}

// OwnedIndexSeeded reports whether the owned index was ever checked against a
// full chainstate walk. False for wallets saved before the owned index existed.
func (w *Disk) OwnedIndexSeeded() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ownedSeeded
}

// RestoreOwnedFromHistory adds coins that wallet history recorded as received,
// that no stored send spent, and that chainstate still holds, when the owned
// index is missing them. History rows reach wallet.db before owned_coins reaches
// wallet.json, so a save that never landed (old format, crash, failed encrypted
// save) leaves the cursor at tip with coins absent from the index. It only adds
// coins; it never removes one.
func (w *Disk) RestoreOwnedFromHistory(utxo *store.UtxoCache, pkhVer, shVer byte) (int, error) {
	if w == nil || utxo == nil || utxo.TipHeight() < 0 {
		return 0, nil
	}
	prior := w.ListScannedTx()
	if len(prior) == 0 {
		return 0, nil
	}
	st := newScanState(w.TrackedScripts(), pkhVer, shVer, prior)
	applyStoredSpends(st.owned, prior, math.MaxInt64, w.LookupTxHex)
	if err := dropOwnedAbsentFromChainstate(st.owned, utxo); err != nil {
		return 0, err
	}
	if len(st.owned) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	if w.ownedCoins == nil {
		w.ownedCoins = make(map[[36]byte]OwnedCoin, len(st.owned))
	}
	added := 0
	for k, c := range st.owned {
		if _, ok := w.ownedCoins[k]; ok {
			continue
		}
		var hash [32]byte
		copy(hash[:], k[:32])
		w.ownedCoins[k] = OwnedCoin{
			TxID:        mempool.TxIDDisplayHex(hash),
			Vout:        binary.LittleEndian.Uint32(k[32:]),
			Value:       c.value,
			PkScript:    append([]byte(nil), c.script...),
			Address:     c.addr,
			BlockHeight: c.height,
		}
		added++
	}
	var saveErr error
	if added > 0 {
		saveErr = w.saveLocked()
	}
	w.mu.Unlock()
	if added == 0 {
		return 0, nil
	}
	// A block connected during the chainstate checks above may have spent one
	// of the restored coins.
	if _, err := w.DropOwnedMissingFromChainstate(utxo); err != nil {
		return added, err
	}
	return added, saveErr
}

// SetChainstate wires the live UTXO set so a wallet coin created at or below
// that tip can be dropped once chainstate no longer contains it.
func (w *Disk) SetChainstate(utxo *store.UtxoCache) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.chainstate = utxo
	w.mu.Unlock()
}

func (w *Disk) chainstateView() *store.UtxoCache {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.chainstate
}

// DropOwnedMissingFromChainstate removes owned coins that chainstate has already
// spent. Coins above the UTXO tip are kept: they are not in chainstate yet.
// A lookup error leaves the set unchanged.
func (w *Disk) DropOwnedMissingFromChainstate(utxo *store.UtxoCache) (int, error) {
	if w == nil || utxo == nil {
		return 0, nil
	}
	tip := utxo.TipHeight()
	if tip < 0 {
		return 0, nil
	}
	w.mu.Lock()
	type cand struct {
		key    [36]byte
		height int64
	}
	cands := make([]cand, 0, len(w.ownedCoins))
	for k, c := range w.ownedCoins {
		if c.BlockHeight < 0 || c.BlockHeight > tip {
			continue
		}
		cands = append(cands, cand{key: k, height: c.BlockHeight})
	}
	w.mu.Unlock()

	gone := make([][36]byte, 0)
	for _, c := range cands {
		var hash [32]byte
		copy(hash[:], c.key[:32])
		vout := binary.LittleEndian.Uint32(c.key[32:])
		live, err := utxo.OutpointUnspent(hash, vout)
		if err != nil {
			return 0, err
		}
		if !live {
			gone = append(gone, c.key)
		}
	}
	if len(gone) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, k := range gone {
		c, ok := w.ownedCoins[k]
		if !ok || c.BlockHeight < 0 || c.BlockHeight > tip {
			continue
		}
		delete(w.ownedCoins, k)
		n++
	}
	if n == 0 {
		return 0, nil
	}
	return n, w.saveLocked()
}

// HasOwnedCoins reports whether the wallet already tracks its own unspent outputs.
func (w *Disk) HasOwnedCoins() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.ownedCoins) > 0
}

// cloneOwnedWalletCoins copies the in-memory owned set for an incremental history scan.
func (w *Disk) cloneOwnedWalletCoins() map[[36]byte]walletCoin {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.ownedCoins) == 0 {
		return nil
	}
	out := make(map[[36]byte]walletCoin, len(w.ownedCoins))
	for k, c := range w.ownedCoins {
		out[k] = walletCoin{
			value:  c.Value,
			script: append([]byte(nil), c.PkScript...),
			addr:   c.Address,
			height: c.BlockHeight,
		}
	}
	return out
}

// replaceOwnedFromScan stores the unspent set a block scan just produced.
// A wallet that already has owned coins keeps them: live connect maintains that
// set, and an incremental tip scan must not wipe it.
func (w *Disk) replaceOwnedFromScan(owned map[[36]byte]walletCoin) error {
	return w.applyOwnedFromScan(owned, false)
}

// replaceOwnedFromScanForce stores the scan result even when the wallet already
// has coins. User rescans use this so a change output missed by an earlier pass
// replaces a stale owned set. An empty result is ignored so a failed scan cannot
// wipe the balance.
func (w *Disk) replaceOwnedFromScanForce(owned map[[36]byte]walletCoin) error {
	return w.applyOwnedFromScan(owned, true)
}

// replaceOwnedFromClonedScan stores the unspent set from a scan that started
// with a copy of the existing coins. Every coin left in that copy was spent by
// a block the scan actually read, including the case where nothing remains.
func (w *Disk) replaceOwnedFromClonedScan(owned map[[36]byte]walletCoin) error {
	if w == nil {
		return nil
	}
	if len(owned) == 0 {
		w.mu.Lock()
		defer w.mu.Unlock()
		if len(w.ownedCoins) == 0 {
			return nil
		}
		w.ownedCoins = make(map[[36]byte]OwnedCoin)
		return w.saveLocked()
	}
	return w.applyOwnedFromScan(owned, true)
}

func (w *Disk) applyOwnedFromScan(owned map[[36]byte]walletCoin, force bool) error {
	if w == nil || len(owned) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !force && len(w.ownedCoins) > 0 {
		return nil
	}
	next := make(map[[36]byte]OwnedCoin, len(owned))
	for k, c := range owned {
		var hash [32]byte
		copy(hash[:], k[:32])
		next[k] = OwnedCoin{
			TxID:        mempool.TxIDDisplayHex(hash),
			Vout:        binary.LittleEndian.Uint32(k[32:]),
			Value:       c.value,
			PkScript:    append([]byte(nil), c.script...),
			Address:     c.addr,
			BlockHeight: c.height,
		}
	}
	w.ownedCoins = next
	return w.saveLocked()
}

// OwnedCoinByOutpoint returns a wallet coin spent by a mempool or block input.
// prevHash is the transaction's internal prevout hash (wire order).
func (w *Disk) OwnedCoinByOutpoint(prevHash [32]byte, vout uint32) (OwnedCoin, bool) {
	if w == nil {
		return OwnedCoin{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	c, ok := w.ownedCoins[walletOutpointKey(prevHash, vout)]
	if !ok {
		return OwnedCoin{}, false
	}
	c.PkScript = append([]byte(nil), c.PkScript...)
	return c, true
}

// OwnedUTXORows returns wallet-owned unspent outputs without scanning global chainstate.
func (w *Disk) OwnedUTXORows() []store.UtxoDumpRow {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	out := make([]store.UtxoDumpRow, 0, len(w.ownedCoins))
	for _, c := range w.ownedCoins {
		out = append(out, store.UtxoDumpRow{
			TxID: c.TxID, Vout: c.Vout, Value: c.Value,
			Height: c.BlockHeight, PkScript: append([]byte(nil), c.PkScript...),
		})
	}
	w.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].TxID == out[j].TxID {
			return out[i].Vout < out[j].Vout
		}
		return out[i].TxID < out[j].TxID
	})
	return out
}

// IndexConnectedBlockRaw updates history and wallet-owned UTXOs from the same
// validated bytes used by ConnectBlock.
func (w *Disk) IndexConnectedBlockRaw(raw []byte, pkhVer, shVer byte, height int64) error {
	if w == nil || len(raw) < 81 {
		return nil
	}
	// Core adds a wallet tx on the block that confirms it. The history scan
	// cursor is often still behind tip, and requiring height == cursor+1
	// dropped the spend and the change output, so the UI kept the old coin.
	contiguous := height == w.MaxScannedBlockHeight()+1
	if !contiguous && !blockMayContainWallet(raw, w.TrackedScripts(), w.ownedOutpointMap()) {
		return nil
	}
	tracked := w.TrackedScripts()
	scriptSet := make(map[string][]byte, len(tracked))
	addrByScript := make(map[string]string, len(tracked))
	for _, pk := range tracked {
		scriptSet[string(pk)] = pk
		addrByScript[string(pk)] = chain.ScriptPubKeyAddress(pk, pkhVer, shVer)
	}
	w.mu.Lock()
	owned := cloneOwnedCoins(w.ownedCoins)
	w.mu.Unlock()
	undo := OwnedBlockUndo{Spent: make(map[[36]byte]OwnedCoin)}
	var rows []ScannedTx
	hexByID := make(map[string]string)
	err := wire.ForEachBlockTx(raw, func(_ uint32, tx *wire.Tx) error {
		if tx == nil {
			return nil
		}
		txid := mempool.TxIDDisplayHex(tx.TxHash())
		var spentTotal int64
		sendAddr := ""
		recvByAddr := make(map[string]int64)
		for _, in := range tx.Vin {
			if consensus.IsNullOutpoint(&in) {
				continue
			}
			key := walletOutpointKey(in.PrevHash, in.PrevIdx)
			coin, ok := owned[key]
			if !ok {
				continue
			}
			undo.Spent[key] = coin
			delete(owned, key)
			spentTotal += coin.Value
			if sendAddr == "" {
				sendAddr = coin.Address
			}
		}
		for i, out := range tx.Vout {
			if _, ok := scriptSet[string(out.PkScript)]; !ok {
				continue
			}
			addr := addrByScript[string(out.PkScript)]
			recvByAddr[addr] += out.Value
			key := walletOutpointKey(tx.TxHash(), uint32(i))
			owned[key] = OwnedCoin{
				TxID: txid, Vout: uint32(i), Value: out.Value,
				PkScript: append([]byte(nil), out.PkScript...), Address: addr, BlockHeight: height,
			}
			undo.Created = append(undo.Created, key)
			rows = append(rows, ScannedTx{
				TxID: txid, Category: "receive", Address: addr,
				AmountKoinu: out.Value, Vout: uint32(i), BlockHeight: height,
			})
		}
		if spentTotal > 0 {
			var totalOut int64
			for _, out := range tx.Vout {
				totalOut += out.Value
			}
			fee := spentTotal - totalOut
			if fee < 0 {
				fee = 0
			}
			dest := PaymentDestAddress(tx.Vout, scriptSet, pkhVer, shVer)
			if dest == "" {
				dest = sendAddr
			}
			rows = append(rows, ScannedTx{
				TxID: txid, Category: "send", Address: dest,
				AmountKoinu: -SendDisplayKoinu(spentTotal, recvByAddr, sendAddr, tx.Vout, scriptSet),
				FeeKoinu:    fee, BlockHeight: height,
			})
		}
		if spentTotal > 0 || len(recvByAddr) > 0 {
			if b, err := tx.Serialize(); err == nil {
				hexByID[txid] = hex.EncodeToString(b)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if contiguous {
		if err := w.persistScannedMergeToDBThrough(height, height, rows, hexByID); err != nil {
			return err
		}
	} else if len(rows) > 0 {
		if err := w.withTxDB(func(db *txdb.DB) error {
			return db.PutTxRows(scannedTxToTxRows(rows))
		}); err != nil {
			return err
		}
		w.rememberTxHexBatch(hexByID)
	}
	w.mu.Lock()
	w.ownedCoins = owned
	if w.ownedUndo == nil {
		w.ownedUndo = make(map[int64]OwnedBlockUndo)
	}
	w.ownedUndo[height] = undo
	if contiguous {
		w.mergeScannedFromHeightLocked(height, rows)
	} else {
		w.upsertScannedLocked(rows)
	}
	lockedBefore := len(w.locked)
	w.lockLockedFamilyCoinsLocked(owned)
	toppedUp := len(rows) > 0 && len(w.topUpImportedHDLocked(rowAddressLookup(rows))) > 0
	saveErr := error(nil)
	if toppedUp || len(rows) > 0 || len(undo.Spent) > 0 || len(undo.Created) > 0 || len(w.locked) != lockedBefore {
		saveErr = w.saveLocked()
	}
	w.mu.Unlock()
	return saveErr
}

// DisconnectBlocksAbove rolls back live wallet state for a normal in-process
// reorg. Without undo data (after a restart) only coins created above
// keepThrough are dropped: a disconnect cannot touch older outputs, and the
// recovery rescan re-adds what the replacement blocks create. A coin a
// disconnected block spent cannot be restored from history, so the next
// chainstate walk puts it back.
func (w *Disk) DisconnectBlocksAbove(keepThrough int64) error {
	if w == nil {
		return nil
	}
	maxHeight := w.MaxScannedBlockHeight()
	spentAbove := false
	if maxHeight > keepThrough {
		for _, row := range w.ListScannedTx() {
			if row.BlockHeight > keepThrough && row.Category == "send" {
				spentAbove = true
				break
			}
		}
	}
	w.mu.Lock()
	missingUndo := false
	for h := maxHeight; h > keepThrough; h-- {
		undo, ok := w.ownedUndo[h]
		if !ok {
			missingUndo = true
			continue
		}
		for _, key := range undo.Created {
			delete(w.ownedCoins, key)
		}
		for key, coin := range undo.Spent {
			w.ownedCoins[key] = coin
		}
		delete(w.ownedUndo, h)
	}
	kept := w.scannedTx[:0]
	for _, row := range w.scannedTx {
		if row.BlockHeight <= keepThrough {
			kept = append(kept, row)
		} else if row.Category == "send" {
			spentAbove = true
		}
	}
	w.scannedTx = kept
	if missingUndo {
		for k, c := range w.ownedCoins {
			if c.BlockHeight > keepThrough {
				delete(w.ownedCoins, k)
			}
		}
		if spentAbove {
			w.ownedSeeded = false
		}
	}
	saveErr := w.saveLocked()
	w.mu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	return w.withTxDB(func(db *txdb.DB) error {
		return db.ReplaceFromHeightThrough(keepThrough+1, keepThrough, nil)
	})
}

func (w *Disk) ownedOutpointMap() map[[36]byte]walletCoin {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[[36]byte]walletCoin, len(w.ownedCoins))
	for k, c := range w.ownedCoins {
		out[k] = walletCoin{value: c.Value, script: c.PkScript, addr: c.Address, height: c.BlockHeight}
	}
	return out
}

// upsertScannedLocked inserts wallet history rows without dropping other heights.
// Caller holds w.mu.
func (w *Disk) upsertScannedLocked(rows []ScannedTx) {
	if len(rows) == 0 {
		return
	}
	type rowKey struct {
		txid, cat, addr string
		vout            uint32
	}
	fresh := make(map[rowKey]ScannedTx, len(rows))
	for _, r := range rows {
		fresh[rowKey{r.TxID, r.Category, r.Address, r.Vout}] = r
	}
	seen := make(map[rowKey]struct{}, len(fresh))
	out := make([]ScannedTx, 0, len(w.scannedTx)+len(rows))
	for _, r := range w.scannedTx {
		k := rowKey{r.TxID, r.Category, r.Address, r.Vout}
		if n, ok := fresh[k]; ok {
			out = append(out, n)
			seen[k] = struct{}{}
			continue
		}
		out = append(out, r)
	}
	for k, r := range fresh {
		if _, ok := seen[k]; ok {
			continue
		}
		out = append(out, r)
	}
	w.scannedTx = out
	_ = w.consumeKeypoolFromScannedLocked(rows)
	w.rebuildUsedRecvScriptsLocked()
}

// ReplayConfirmedSpends applies remembered wallet transactions whose inputs are
// still in the owned set but already spent in chainstate. Live indexing used to
// ignore those blocks when the history cursor was behind tip.
func (w *Disk) ReplayConfirmedSpends(utxo *store.UtxoCache, heightOf func(txid string) (int64, bool), pkhVer, shVer byte) (int, error) {
	if w == nil {
		return 0, nil
	}
	hexes := w.ListRememberedTxHex()
	n := 0
	for txid, hexStr := range hexes {
		rawTx, err := hex.DecodeString(hexStr)
		if err != nil || len(rawTx) == 0 {
			continue
		}
		tx, err := wire.DeserializeTx(rawTx)
		if err != nil {
			continue
		}
		spendsOwned := false
		stillUnspent := false
		w.mu.Lock()
		for _, in := range tx.Vin {
			if consensus.IsNullOutpoint(&in) {
				continue
			}
			key := walletOutpointKey(in.PrevHash, in.PrevIdx)
			if _, ok := w.ownedCoins[key]; !ok {
				continue
			}
			spendsOwned = true
			if utxo != nil {
				if _, live := utxo.LookupOutpoint(in.PrevHash, in.PrevIdx); live {
					stillUnspent = true
				}
			}
		}
		w.mu.Unlock()
		if !spendsOwned || stillUnspent {
			continue
		}
		h, ok := heightOf(txid)
		if !ok || h < 0 {
			continue
		}
		var hdr [80]byte
		blk, err := wire.SerializeBlockFromTxRaws(hdr, nil, [][]byte{rawTx})
		if err != nil {
			continue
		}
		if err := w.IndexConnectedBlockRaw(blk, pkhVer, shVer, h); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// lockLockedFamilyCoinsLocked keeps a child's coins out of the parent coin selection.
// Caller holds w.mu. Coins for a member with spending unlocked are left alone.
func (w *Disk) lockLockedFamilyCoinsLocked(owned map[[36]byte]OwnedCoin) {
	if len(w.familyMembers) == 0 || len(owned) == 0 {
		return
	}
	blocked := make(map[string]struct{})
	for _, m := range w.familyMembers {
		if m.SpendUnlocked || m.Address == "" {
			continue
		}
		blocked[m.Address] = struct{}{}
	}
	if len(blocked) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(w.locked))
	for _, o := range w.locked {
		seen[o.TxID+":"+strconv.FormatUint(uint64(o.Vout), 10)] = struct{}{}
	}
	for _, c := range owned {
		if _, ok := blocked[c.Address]; !ok || c.TxID == "" {
			continue
		}
		id := normTxID(c.TxID)
		key := id + ":" + strconv.FormatUint(uint64(c.Vout), 10)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		w.locked = append(w.locked, LockedOutpoint{TxID: id, Vout: c.Vout})
	}
}
