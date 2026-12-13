// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"dogego/chain"
	"dogego/secp256k1"
)

// importedHDGap is how many unused receive and change addresses an added seed
// keeps past its highest used index, the same lookahead as Core's default
// keypool (-keypool=100). Index 0 is that imported wallet. Every later index is
// one of its addresses and blocks deleting the seed.
const importedHDGap = 100

// Imported seed derivation schemes. An empty scheme is BIP44 (m/44'/3'/0'/c/i).
// Core wallet.dat HD seeds use m/0'/0'/i' for receive; hdchain version 2 and
// later add m/0'/1'/i' for change, earlier versions draw change from receive.
const (
	importedSchemeCore      = "core"
	importedSchemeCoreSplit = "core_split"
)

// retainedAddress is a key that left a list (family) but stays in the wallet.
type retainedAddress struct {
	Address string `json:"address"`
	Path    string `json:"path,omitempty"`
	Index   uint32 `json:"index"`
	Label   string `json:"label,omitempty"`
	Branch  string `json:"branch,omitempty"`
}

type importedHDSecret struct {
	ID      string `json:"id"`
	SeedHex string `json:"seed_hex"`
	Scheme  string `json:"scheme,omitempty"`
}

// importedHDDisk is one seed added next to the HD wallet (BIP39 or a Core
// wallet.dat HD seed). The seed hex is omitted from wallet.json while the
// wallet is encrypted.
type importedHDDisk struct {
	ID             string   `json:"id"`
	Scheme         string   `json:"scheme,omitempty"`
	SeedHex        string   `json:"seed_hex,omitempty"`
	Receive        []string `json:"receive,omitempty"`
	Change         []string `json:"change,omitempty"`
	RevokedReceive []uint32 `json:"revoked_receive,omitempty"`
	RevokedChange  []uint32 `json:"revoked_change,omitempty"`
}

type importedHDAccount struct {
	ID             string
	Scheme         string
	Seed           []byte
	Receive        []string
	Change         []string
	RevokedReceive map[uint32]struct{}
	RevokedChange  map[uint32]struct{}
}

func (a importedHDAccount) isCore() bool {
	return a.Scheme == importedSchemeCore || a.Scheme == importedSchemeCoreSplit
}

// hasChangeBranch is false for a Core seed from before the hdchain split.
func (a importedHDAccount) hasChangeBranch() bool {
	return a.Scheme != importedSchemeCore
}

func (a importedHDAccount) receivePath(i uint32) []uint32 {
	if a.isCore() {
		return []uint32{hardenedFlag, hardenedFlag, hardenedFlag + i}
	}
	return bip44ReceivePath(0, i)
}

func (a importedHDAccount) changePath(i uint32) []uint32 {
	if a.isCore() {
		return []uint32{hardenedFlag, hardenedFlag + 1, hardenedFlag + i}
	}
	return bip44ChangePath(0, i)
}

// ForgetOutcome is the result of a confirmed address-book removal.
type ForgetOutcome struct {
	CreatedEmpty bool `json:"created_empty,omitempty"`
}

func (w *Disk) receiveRevoked(i uint32) bool {
	_, ok := w.hdRevokedReceive[i]
	return ok
}

func (w *Disk) changeRevoked(i uint32) bool {
	_, ok := w.hdRevokedChange[i]
	return ok
}

func (w *Disk) familyRevoked(i uint32) bool {
	_, ok := w.hdRevokedFamily[i]
	return ok
}

func (a importedHDAccount) recvRevoked(i uint32) bool {
	_, ok := a.RevokedReceive[i]
	return ok
}

func (a importedHDAccount) chgRevoked(i uint32) bool {
	_, ok := a.RevokedChange[i]
	return ok
}

func (w *Disk) inReceivePool(i uint32) bool {
	for _, k := range w.hdKeypool {
		if k == i {
			return true
		}
	}
	return false
}

func (w *Disk) inChangePool(i uint32) bool {
	for _, k := range w.hdChangeKeypool {
		if k == i {
			return true
		}
	}
	return false
}

// hdBlockingChildCountLocked is the number of addresses that still belong to
// the HD seed, other than its own receive address. Unused keypool slots are
// lookahead, not issued wallets. Caller holds w.mu.
func (w *Disk) hdBlockingChildCountLocked() int {
	if !w.hdEnabled() {
		return 0
	}
	n := 0
	for i := uint32(1); i < w.hdExternalNext; i++ {
		if w.receiveRevoked(i) || w.inReceivePool(i) {
			continue
		}
		n++
	}
	for i := uint32(0); i < w.hdChangeNext; i++ {
		if w.changeRevoked(i) || w.inChangePool(i) {
			continue
		}
		n++
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		n++
	}
	n += len(w.familyMembers)
	for _, r := range w.retained {
		if r.Branch == "family" && !w.familyRevoked(r.Index) {
			n++
		}
	}
	n += len(w.bankChecks)
	n += len(w.multisigs)
	return n
}

func importedChildCount(a importedHDAccount) int {
	n := 0
	for i := 1; i < len(a.Receive); i++ {
		if !a.recvRevoked(uint32(i)) {
			n++
		}
	}
	for i := 0; i < len(a.Change); i++ {
		if !a.chgRevoked(uint32(i)) {
			n++
		}
	}
	return n
}

func (w *Disk) retainFamilyAddressLocked(m FamilyMember) {
	if m.Address == "" || w.familyRevoked(m.Index) {
		return
	}
	for _, r := range w.retained {
		if r.Address == m.Address {
			return
		}
	}
	path := strings.TrimSpace(m.Path)
	if path == "" {
		path = familyPathText(m.Index)
	}
	label := strings.TrimSpace(m.Name)
	if label != "" {
		if w.labels == nil {
			w.labels = make(map[string]string)
		}
		if strings.TrimSpace(w.labels[m.Address]) == "" {
			w.labels[m.Address] = label
		}
	}
	w.retained = append(w.retained, retainedAddress{
		Address: m.Address, Path: path, Index: m.Index, Label: label, Branch: "family",
	})
}

func uint32Set(ids []uint32) map[uint32]struct{} {
	if len(ids) == 0 {
		return nil
	}
	m := make(map[uint32]struct{}, len(ids))
	for _, id := range ids {
		m[id] = struct{}{}
	}
	return m
}

func uint32List(m map[uint32]struct{}) []uint32 {
	if len(m) == 0 {
		return nil
	}
	out := make([]uint32, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (w *Disk) loadRetention(df diskFile) {
	w.hdRevokedReceive = uint32Set(df.HDRevokedReceive)
	w.hdRevokedChange = uint32Set(df.HDRevokedChange)
	w.hdRevokedFamily = uint32Set(df.HDRevokedFamily)
	w.hdNodeTipRevoked = df.HDNodeTipRevoked
	w.retained = append([]retainedAddress(nil), df.RetainedAddresses...)
	w.importedHD = nil
	for _, row := range df.ImportedHD {
		if strings.TrimSpace(row.ID) == "" || len(row.Receive) == 0 {
			continue
		}
		acc := importedHDAccount{
			ID:             row.ID,
			Scheme:         row.Scheme,
			Receive:        append([]string(nil), row.Receive...),
			Change:         append([]string(nil), row.Change...),
			RevokedReceive: uint32Set(row.RevokedReceive),
			RevokedChange:  uint32Set(row.RevokedChange),
		}
		if hx := strings.TrimSpace(row.SeedHex); hx != "" {
			if raw, err := hex.DecodeString(stringsTrimHex(hx)); err == nil && len(raw) >= 16 && len(raw) <= 64 {
				acc.Seed = raw
			}
		}
		w.importedHD = append(w.importedHD, acc)
	}
}

func (w *Disk) writeRetentionLocked(df *diskFile) {
	df.HDRevokedReceive = uint32List(w.hdRevokedReceive)
	df.HDRevokedChange = uint32List(w.hdRevokedChange)
	df.HDRevokedFamily = uint32List(w.hdRevokedFamily)
	df.HDNodeTipRevoked = w.hdNodeTipRevoked
	if len(w.retained) > 0 {
		df.RetainedAddresses = append([]retainedAddress(nil), w.retained...)
	}
	if len(w.importedHD) == 0 {
		return
	}
	df.ImportedHD = make([]importedHDDisk, len(w.importedHD))
	for i, acc := range w.importedHD {
		row := importedHDDisk{
			ID:             acc.ID,
			Scheme:         acc.Scheme,
			Receive:        append([]string(nil), acc.Receive...),
			Change:         append([]string(nil), acc.Change...),
			RevokedReceive: uint32List(acc.RevokedReceive),
			RevokedChange:  uint32List(acc.RevokedChange),
		}
		if !w.encrypted && len(acc.Seed) >= 16 {
			row.SeedHex = hex.EncodeToString(acc.Seed)
		}
		df.ImportedHD[i] = row
	}
}

func (w *Disk) importedSecretsLocked() []importedHDSecret {
	if len(w.importedHD) == 0 {
		return nil
	}
	out := make([]importedHDSecret, 0, len(w.importedHD))
	for _, acc := range w.importedHD {
		if len(acc.Seed) < 16 {
			continue
		}
		out = append(out, importedHDSecret{ID: acc.ID, SeedHex: hex.EncodeToString(acc.Seed), Scheme: acc.Scheme})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (w *Disk) applyImportedSecretsLocked(rows []importedHDSecret) {
	for _, row := range rows {
		raw, err := hex.DecodeString(stringsTrimHex(row.SeedHex))
		if err != nil || len(raw) < 16 || len(raw) > 64 {
			continue
		}
		found := false
		for i := range w.importedHD {
			if w.importedHD[i].ID != row.ID {
				continue
			}
			w.importedHD[i].Seed = append([]byte(nil), raw...)
			if len(w.importedHD[i].Receive) == 0 {
				if acc, _, err := newImportedHDAccountScheme(raw, w.addrVer, w.importedHD[i].Scheme, 0, 0); err == nil {
					acc.ID = w.importedHD[i].ID
					acc.RevokedReceive = w.importedHD[i].RevokedReceive
					acc.RevokedChange = w.importedHD[i].RevokedChange
					w.importedHD[i] = acc
				}
			} else {
				w.repairImportedMnemonicLocked(&w.importedHD[i])
			}
			found = true
			break
		}
		if found {
			continue
		}
		acc, _, err := newImportedHDAccountScheme(raw, w.addrVer, row.Scheme, 0, 0)
		if err != nil {
			continue
		}
		if row.ID != "" {
			acc.ID = row.ID
		}
		w.importedHD = append(w.importedHD, acc)
	}
	w.ensureImportedLookaheadLocked()
}

func (w *Disk) wipeImportedSeedsLocked() {
	for i := range w.importedHD {
		wipeBytes(w.importedHD[i].Seed)
		w.importedHD[i].Seed = nil
	}
}

func newImportedHDAccount(seed []byte, addrVer byte) (importedHDAccount, string, error) {
	return newImportedHDAccountScheme(seed, addrVer, "", 0, 0)
}

// newImportedHDAccountScheme derives an imported seed's receive and change
// addresses: everything below the given issued counts plus importedHDGap
// unused ones. A Core wallet.dat passes its hdchain counters as the issued counts.
func newImportedHDAccountScheme(seed []byte, addrVer byte, scheme string, recvIssued, chgIssued uint32) (importedHDAccount, string, error) {
	acc := importedHDAccount{
		ID:     newToolID(),
		Scheme: scheme,
		Seed:   append([]byte(nil), seed...),
	}
	if _, err := acc.extend(addrVer, recvIssued+importedHDGap, chgIssued+importedHDGap); err != nil {
		return importedHDAccount{}, "", err
	}
	if len(acc.Receive) == 0 {
		return importedHDAccount{}, "", fmt.Errorf("imported seed derived no address")
	}
	return acc, acc.Receive[0], nil
}

// extend derives receive and change addresses until each branch holds at least
// recvN and chgN. It returns the scripts it added. The seed must be loaded.
func (a *importedHDAccount) extend(addrVer byte, recvN, chgN uint32) ([][]byte, error) {
	if len(a.Seed) < 16 {
		return nil, nil
	}
	if recvN > importedHDMaxIndex {
		recvN = importedHDMaxIndex
	}
	if chgN > importedHDMaxIndex {
		chgN = importedHDMaxIndex
	}
	if !a.hasChangeBranch() {
		chgN = 0
	}
	var added [][]byte
	for uint32(len(a.Receive)) < recvN {
		d, err := deriveHDAt(a.Seed, addrVer, a.receivePath(uint32(len(a.Receive))))
		if err != nil {
			return added, err
		}
		a.Receive = append(a.Receive, d.Addr)
		added = append(added, d.Script)
	}
	for uint32(len(a.Change)) < chgN {
		d, err := deriveHDAt(a.Seed, addrVer, a.changePath(uint32(len(a.Change))))
		if err != nil {
			return added, err
		}
		a.Change = append(a.Change, d.Addr)
		added = append(added, d.Script)
	}
	return added, nil
}

// importedHDMaxIndex bounds one imported branch. Core's own pool replay scan
// stops at the same depth.
const importedHDMaxIndex = poolReplayScanCap

// topUpImportedHDLocked keeps importedHDGap unused addresses past the highest
// used index on each branch of every imported seed whose key is loaded, the
// way Core tops up its keypool when a wallet transaction uses a pool key.
// used reports whether an address has wallet history or an unspent coin.
// Returns the scripts it added. Caller holds w.mu.
func (w *Disk) topUpImportedHDLocked(used func(addr string) bool) [][]byte {
	var added [][]byte
	for i := range w.importedHD {
		acc := &w.importedHD[i]
		if len(acc.Seed) < 16 {
			continue
		}
		recvN, chgN := uint32(importedHDGap), uint32(importedHDGap)
		for j := len(acc.Receive) - 1; j >= 0; j-- {
			if used(acc.Receive[j]) {
				recvN = uint32(j) + 1 + importedHDGap
				break
			}
		}
		for j := len(acc.Change) - 1; j >= 0; j-- {
			if used(acc.Change[j]) {
				chgN = uint32(j) + 1 + importedHDGap
				break
			}
		}
		s, _ := acc.extend(w.addrVer, recvN, chgN)
		added = append(added, s...)
	}
	return added
}

// usedAddressLookupLocked returns a check for addresses that have wallet history
// or an unspent coin. Caller holds w.mu.
func (w *Disk) usedAddressLookupLocked() func(string) bool {
	used := make(map[string]struct{}, len(w.scannedTx)+len(w.ownedCoins))
	for _, r := range w.scannedTx {
		if r.Address != "" {
			used[r.Address] = struct{}{}
		}
	}
	for _, c := range w.ownedCoins {
		addr := c.Address
		if addr == "" {
			addr = chain.ScriptPubKeyAddress(c.PkScript, w.addrVer, 0)
		}
		if addr != "" {
			used[addr] = struct{}{}
		}
	}
	return func(addr string) bool {
		_, ok := used[addr]
		return ok
	}
}

// ensureImportedLookaheadLocked tops up imported seeds from the wallet's whole
// history and coins. Addresses added here may already have been paid before
// this node tracked them (a seed imported with a smaller lookahead, or used
// past it by another wallet), so the owned index is walked against chainstate
// again. Caller holds w.mu.
func (w *Disk) ensureImportedLookaheadLocked() bool {
	if len(w.importedHD) == 0 {
		return false
	}
	if len(w.topUpImportedHDLocked(w.usedAddressLookupLocked())) == 0 {
		return false
	}
	w.ownedSeeded = false
	return true
}

// repairImportedMnemonicLocked rewrites an imported phrase that was derived with
// the old non-hardened step. The BIP44 addresses replace that list. The previous
// addresses stay as extra keys so a payment to them can still be spent.
func (w *Disk) repairImportedMnemonicLocked(acc *importedHDAccount) bool {
	if acc == nil || acc.isCore() || len(acc.Seed) < 16 || len(acc.Receive) == 0 {
		return false
	}
	standard, err := deriveHDAt(acc.Seed, w.addrVer, bip44ReceivePath(0, 0))
	if err != nil || standard.Addr == acc.Receive[0] {
		return false
	}
	legacy, err := deriveHDAtMode(acc.Seed, w.addrVer, bip44ReceivePath(0, 0), true)
	if err != nil || legacy.Addr != acc.Receive[0] {
		return false
	}
	keep := func(path []uint32) {
		d, err := deriveHDAtMode(acc.Seed, w.addrVer, path, true)
		if err != nil || d.Priv == nil {
			return
		}
		hx := hex.EncodeToString(d.Priv.Serialize())
		if w.priv != nil && hex.EncodeToString(w.priv.Serialize()) == hx {
			return
		}
		for _, existing := range w.extraPrivHex {
			if existing == hx {
				return
			}
		}
		w.extraPrivHex = append(w.extraPrivHex, hx)
		if w.labels == nil {
			w.labels = make(map[string]string)
		}
		if strings.TrimSpace(w.labels[d.Addr]) == "" {
			w.labels[d.Addr] = "Earlier import, not BIP44"
		}
	}
	for i := range acc.Receive {
		keep(bip44ReceivePath(0, uint32(i)))
	}
	for i := range acc.Change {
		keep(bip44ChangePath(0, uint32(i)))
	}
	rebuilt, _, err := newImportedHDAccount(acc.Seed, w.addrVer)
	if err != nil {
		return false
	}
	acc.Receive = rebuilt.Receive
	acc.Change = rebuilt.Change
	return true
}

// addMnemonicLocked stores seed beside the current wallet. Caller holds w.mu.
func (w *Disk) addMnemonicLocked(seed []byte) (string, error) {
	if w.hdEnabled() && bytes.Equal(w.hdSeed, seed) {
		d, err := w.deriveReceive(0)
		if err != nil {
			return "", err
		}
		return d.Addr, nil
	}
	for i := range w.importedHD {
		if !w.importedHD[i].isCore() && bytes.Equal(w.importedHD[i].Seed, seed) && len(w.importedHD[i].Receive) > 0 {
			w.repairImportedMnemonicLocked(&w.importedHD[i])
			if len(w.importedHD[i].Receive) > 0 {
				return w.importedHD[i].Receive[0], nil
			}
		}
	}
	acc, root, err := newImportedHDAccount(seed, w.addrVer)
	if err != nil {
		return "", err
	}
	w.importedHD = append(w.importedHD, acc)
	w.ownedSeeded = false
	return root, nil
}

// AddCoreHDSeed adds the HD seed of a Core wallet.dat beside this wallet, so
// addresses Core derived after the file was saved are found too. extIssued and
// intIssued are the hdchain counters; split is true for hdchain version 2 and
// later (separate change chain). Import the file's keys first: matched counts
// derived addresses that are also imported keys. When Core says it issued keys
// and none match, the derivation is not Core's and the seed is refused rather
// than tracking addresses that are not this wallet's.
// Returns the seed's first receive address.
func (w *Disk) AddCoreHDSeed(seed []byte, split bool, extIssued, intIssued uint32) (root string, matched int, err error) {
	if err := w.requireUnlocked(); err != nil {
		return "", 0, err
	}
	if len(seed) < 16 || len(seed) > 64 {
		return "", 0, fmt.Errorf("core hd seed length %d out of range", len(seed))
	}
	scheme := importedSchemeCore
	if split {
		scheme = importedSchemeCoreSplit
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.importedHD {
		acc := &w.importedHD[i]
		if !acc.isCore() || !bytes.Equal(acc.Seed, seed) {
			continue
		}
		if len(acc.Receive) == 0 {
			return "", 0, fmt.Errorf("core hd seed has no address")
		}
		if added, _ := acc.extend(w.addrVer, extIssued+importedHDGap, intIssued+importedHDGap); len(added) > 0 {
			w.ownedSeeded = false
			if err := w.saveLocked(); err != nil {
				return "", 0, err
			}
		}
		return acc.Receive[0], w.importedKeyMatchesLocked(*acc), nil
	}
	acc, root, err := newImportedHDAccountScheme(seed, w.addrVer, scheme, extIssued, intIssued)
	if err != nil {
		return "", 0, err
	}
	matched = w.importedKeyMatchesLocked(acc)
	if extIssued > 0 && matched == 0 {
		return "", 0, fmt.Errorf("wallet.dat HD seed does not derive any of its own keys; HD lookahead not added")
	}
	w.importedHD = append(w.importedHD, acc)
	w.ownedSeeded = false
	w.ensureImportedLookaheadLocked()
	if err := w.saveLocked(); err != nil {
		return "", 0, err
	}
	return root, matched, nil
}

// importedKeyMatchesLocked counts acc addresses that are also imported keys.
func (w *Disk) importedKeyMatchesLocked(acc importedHDAccount) int {
	have := make(map[string]struct{}, len(w.importedPubScripts))
	for _, pk := range w.importedPubScripts {
		have[string(pk)] = struct{}{}
	}
	n := 0
	for _, list := range [][]string{acc.Receive, acc.Change} {
		for _, addr := range list {
			if _, ok := have[string(p2pkhScriptFromHash160(w.addrVer, addr))]; ok {
				n++
			}
		}
	}
	return n
}

func (w *Disk) appendKeptScriptsLocked(out [][]byte) [][]byte {
	seen := make(map[string]struct{}, len(out))
	for _, s := range out {
		seen[string(s)] = struct{}{}
	}
	add := func(script []byte) {
		if len(script) == 0 {
			return
		}
		if _, ok := seen[string(script)]; ok {
			return
		}
		seen[string(script)] = struct{}{}
		out = append(out, append([]byte(nil), script...))
	}
	for _, r := range w.retained {
		if r.Branch == "family" && w.familyRevoked(r.Index) {
			continue
		}
		add(p2pkhScriptFromHash160(w.addrVer, r.Address))
	}
	for _, acc := range w.importedHD {
		for i, addr := range acc.Receive {
			if acc.recvRevoked(uint32(i)) {
				continue
			}
			add(p2pkhScriptFromHash160(w.addrVer, addr))
		}
		for i, addr := range acc.Change {
			if acc.chgRevoked(uint32(i)) {
				continue
			}
			add(p2pkhScriptFromHash160(w.addrVer, addr))
		}
	}
	for _, pk := range w.importedPubScripts {
		add(pk)
	}
	return out
}

func (w *Disk) privKeyRetainedLocked(addr string) (*secp256k1.PrivateKey, error) {
	if !w.hdEnabled() {
		return nil, nil
	}
	for _, r := range w.retained {
		if r.Address != addr {
			continue
		}
		if r.Branch == "family" && w.familyRevoked(r.Index) {
			return nil, fmt.Errorf("address was removed from this wallet")
		}
		d, err := w.deriveHD(w.hdSeed, bip44FamilyPath(0, r.Index))
		if err != nil {
			return nil, err
		}
		if d.Addr != addr {
			return nil, fmt.Errorf("address was removed from this wallet")
		}
		return d.Priv, nil
	}
	return nil, nil
}

func (w *Disk) privKeyImportedLocked(addr string) (*secp256k1.PrivateKey, error) {
	for _, acc := range w.importedHD {
		if len(acc.Seed) < 16 {
			continue
		}
		for i, got := range acc.Receive {
			if got != addr {
				continue
			}
			if acc.recvRevoked(uint32(i)) {
				return nil, fmt.Errorf("address was removed from this wallet")
			}
			d, err := deriveHDAt(acc.Seed, w.addrVer, acc.receivePath(uint32(i)))
			if err != nil {
				return nil, err
			}
			return d.Priv, nil
		}
		for i, got := range acc.Change {
			if got != addr {
				continue
			}
			if acc.chgRevoked(uint32(i)) {
				return nil, fmt.Errorf("address was removed from this wallet")
			}
			d, err := deriveHDAt(acc.Seed, w.addrVer, acc.changePath(uint32(i)))
			if err != nil {
				return nil, err
			}
			return d.Priv, nil
		}
	}
	return nil, nil
}

// ForgetAddress permanently drops one address after the caller repeats it.
// The HD seed is removed only when that wallet has no other addresses left.
func (w *Disk) ForgetAddress(addr, confirm string) (ForgetOutcome, error) {
	if err := w.requireUnlocked(); err != nil {
		return ForgetOutcome{}, err
	}
	addr = strings.TrimSpace(addr)
	confirm = strings.TrimSpace(confirm)
	if addr == "" || addr != confirm {
		return ForgetOutcome{}, fmt.Errorf("type the dogecoin address to confirm permanent removal")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out ForgetOutcome
	handled, err := w.forgetAddressLocked(addr, &out)
	if err != nil {
		return ForgetOutcome{}, err
	}
	if !handled {
		return ForgetOutcome{}, fmt.Errorf("address is not in this wallet")
	}
	if err := w.saveLocked(); err != nil {
		return ForgetOutcome{}, err
	}
	return out, nil
}

func (w *Disk) forgetAddressLocked(addr string, out *ForgetOutcome) (bool, error) {
	if w.hdEnabled() {
		if ok, err := w.forgetPrimaryHDLocked(addr, out); ok || err != nil {
			return ok, err
		}
	}
	if ok, err := w.forgetImportedLocked(addr); ok || err != nil {
		return ok, err
	}
	if w.forgetCheckLocked(addr) || w.forgetMultisigLocked(addr) {
		w.dropLabelLocked(addr)
		return true, nil
	}
	if w.forgetExtraLocked(addr, out) {
		w.dropLabelLocked(addr)
		return true, nil
	}
	if w.forgetWatchLocked(addr) {
		w.dropLabelLocked(addr)
		return true, nil
	}
	if _, ok := w.labels[addr]; ok {
		w.dropLabelLocked(addr)
		return true, nil
	}
	return false, nil
}

func (w *Disk) dropExtraForAddressLocked(addr string) {
	if len(w.extraPrivHex) == 0 {
		return
	}
	next := w.extraPrivHex[:0]
	for _, hx := range w.extraPrivHex {
		raw, err := hex.DecodeString(strings.TrimSpace(hx))
		if err != nil || len(raw) != 32 {
			next = append(next, hx)
			continue
		}
		_, pub := secp256k1.PrivKeyFromBytes(raw)
		if pub != nil && p2pkh(w.addrVer, pub) == addr {
			continue
		}
		next = append(next, hx)
	}
	w.extraPrivHex = next
}

func (w *Disk) dropLabelLocked(addr string) {
	if w.labels == nil {
		return
	}
	delete(w.labels, addr)
	if len(w.labels) == 0 {
		w.labels = nil
	}
}

func (w *Disk) forgetPrimaryHDLocked(addr string, out *ForgetOutcome) (bool, error) {
	for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
		if w.receiveRevoked(i) {
			continue
		}
		d, err := w.deriveReceive(i)
		if err != nil || d.Addr != addr {
			continue
		}
		if i == 0 {
			if n := w.hdBlockingChildCountLocked(); n > 0 {
				return true, fmt.Errorf("this HD wallet still has other addresses; remove those from the address book first")
			}
			return true, w.removePrimaryHDLocked(out)
		}
		w.revokeReceiveLocked(i)
		w.dropExtraForAddressLocked(addr)
		w.dropLabelLocked(addr)
		return true, nil
	}
	for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
		if w.changeRevoked(i) {
			continue
		}
		d, err := w.deriveChange(i)
		if err != nil || d.Addr != addr {
			continue
		}
		w.revokeChangeLocked(i)
		w.dropExtraForAddressLocked(addr)
		w.dropLabelLocked(addr)
		return true, nil
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		if d, err := w.deriveNodeTip(0); err == nil && d.Addr == addr {
			w.hdNodeTipEnabled = false
			w.hdNodeTipRevoked = true
			w.dropExtraForAddressLocked(addr)
			w.dropLabelLocked(addr)
			return true, nil
		}
	}
	for i := 0; i < len(w.familyMembers); i++ {
		m := w.familyMembers[i]
		if m.Address != addr {
			continue
		}
		w.revokeFamilyLocked(m.Index)
		w.familyMembers = append(w.familyMembers[:i], w.familyMembers[i+1:]...)
		w.dropRetainedLocked(addr)
		w.dropExtraForAddressLocked(addr)
		w.dropLabelLocked(addr)
		return true, nil
	}
	for _, r := range w.retained {
		if r.Address != addr || w.familyRevoked(r.Index) {
			continue
		}
		w.revokeFamilyLocked(r.Index)
		w.dropRetainedLocked(addr)
		w.dropExtraForAddressLocked(addr)
		w.dropLabelLocked(addr)
		return true, nil
	}
	return false, nil
}

func (w *Disk) revokeReceiveLocked(i uint32) {
	if w.hdRevokedReceive == nil {
		w.hdRevokedReceive = make(map[uint32]struct{})
	}
	w.hdRevokedReceive[i] = struct{}{}
	next := w.hdKeypool[:0]
	for _, k := range w.hdKeypool {
		if k != i {
			next = append(next, k)
		}
	}
	w.hdKeypool = next
}

func (w *Disk) revokeChangeLocked(i uint32) {
	if w.hdRevokedChange == nil {
		w.hdRevokedChange = make(map[uint32]struct{})
	}
	w.hdRevokedChange[i] = struct{}{}
	next := w.hdChangeKeypool[:0]
	for _, k := range w.hdChangeKeypool {
		if k != i {
			next = append(next, k)
		}
	}
	w.hdChangeKeypool = next
}

func (w *Disk) revokeFamilyLocked(i uint32) {
	if w.hdRevokedFamily == nil {
		w.hdRevokedFamily = make(map[uint32]struct{})
	}
	w.hdRevokedFamily[i] = struct{}{}
}

func (w *Disk) dropRetainedLocked(addr string) {
	next := w.retained[:0]
	for _, r := range w.retained {
		if r.Address == addr {
			continue
		}
		next = append(next, r)
	}
	w.retained = next
}

func (w *Disk) removePrimaryHDLocked(out *ForgetOutcome) error {
	w.hdSeed = nil
	w.hdKeypool = nil
	w.hdChangeKeypool = nil
	w.hdKeypoolCoreIdx = nil
	w.hdExternalNext = 0
	w.hdChangeNext = 0
	w.hdNodeTipEnabled = false
	w.hdNodeTipRevoked = false
	w.hdRevokedReceive = nil
	w.hdRevokedChange = nil
	w.hdRevokedFamily = nil
	w.hdPubScripts = nil
	w.familyMembers = nil
	w.retained = nil
	if len(w.importedHD) > 0 && len(w.importedHD[0].Seed) >= 16 {
		d, err := deriveHDAt(w.importedHD[0].Seed, w.addrVer, w.importedHD[0].receivePath(0))
		if err != nil {
			return err
		}
		w.priv = d.Priv
		w.addr = d.Addr
		return nil
	}
	if len(w.extraPrivHex) > 0 {
		raw, err := hex.DecodeString(w.extraPrivHex[0])
		if err != nil || len(raw) != 32 {
			return fmt.Errorf("imported key is unreadable")
		}
		priv, _ := secp256k1.PrivKeyFromBytes(raw)
		w.priv = priv
		w.addr = p2pkh(w.addrVer, priv.PubKey())
		return nil
	}
	if err := w.initHDLocked(); err != nil {
		return err
	}
	if out != nil {
		out.CreatedEmpty = true
	}
	return nil
}

func (w *Disk) forgetImportedLocked(addr string) (bool, error) {
	for ai := range w.importedHD {
		acc := &w.importedHD[ai]
		for i, got := range acc.Receive {
			if got != addr || acc.recvRevoked(uint32(i)) {
				continue
			}
			if i == 0 {
				if importedChildCount(*acc) > 0 {
					return true, fmt.Errorf("this HD wallet still has other addresses; remove those from the address book first")
				}
				w.importedHD = append(w.importedHD[:ai], w.importedHD[ai+1:]...)
				w.dropLabelLocked(addr)
				return true, nil
			}
			if acc.RevokedReceive == nil {
				acc.RevokedReceive = make(map[uint32]struct{})
			}
			acc.RevokedReceive[uint32(i)] = struct{}{}
			w.dropExtraForAddressLocked(addr)
			w.dropLabelLocked(addr)
			return true, nil
		}
		for i, got := range acc.Change {
			if got != addr || acc.chgRevoked(uint32(i)) {
				continue
			}
			if acc.RevokedChange == nil {
				acc.RevokedChange = make(map[uint32]struct{})
			}
			acc.RevokedChange[uint32(i)] = struct{}{}
			w.dropExtraForAddressLocked(addr)
			w.dropLabelLocked(addr)
			return true, nil
		}
	}
	return false, nil
}

func (w *Disk) forgetCheckLocked(addr string) bool {
	next := w.bankChecks[:0]
	found := false
	var dropped string
	for _, c := range w.bankChecks {
		if c.Address == addr {
			found = true
			dropped = c.ID
			continue
		}
		next = append(next, c)
	}
	if !found {
		return false
	}
	w.bankChecks = next
	if dropped != "" && w.checkKeyHex != nil {
		delete(w.checkKeyHex, dropped)
	}
	return true
}

func (w *Disk) forgetMultisigLocked(addr string) bool {
	next := w.multisigs[:0]
	found := false
	for _, m := range w.multisigs {
		if m.Address == addr {
			found = true
			continue
		}
		next = append(next, m)
	}
	if !found {
		return false
	}
	w.multisigs = next
	return true
}

func (w *Disk) forgetExtraLocked(addr string, out *ForgetOutcome) bool {
	next := w.extraPrivHex[:0]
	found := false
	for _, hx := range w.extraPrivHex {
		raw, err := hex.DecodeString(strings.TrimSpace(hx))
		if err != nil || len(raw) != 32 {
			next = append(next, hx)
			continue
		}
		priv, pub := secp256k1.PrivKeyFromBytes(raw)
		if priv == nil || pub == nil || p2pkh(w.addrVer, pub) != addr {
			next = append(next, hx)
			continue
		}
		found = true
	}
	if !found {
		if w.hdEnabled() || w.addr != addr || w.priv == nil {
			return false
		}
		// Legacy spend key with no HD seed.
		w.extraPrivHex = next
		_ = w.removePrimaryHDLocked(out)
		return true
	}
	w.extraPrivHex = next
	if !w.hdEnabled() && w.addr == addr {
		_ = w.removePrimaryHDLocked(out)
	}
	return true
}

func (w *Disk) forgetWatchLocked(addr string) bool {
	if len(w.watchScripts) == 0 {
		return false
	}
	next := w.watchScripts[:0]
	found := false
	for _, pk := range w.watchScripts {
		got := chain.ScriptPubKeyAddress(pk, w.pkhVer, w.shVer)
		if got == "" {
			got = chain.ScriptPubKeyAddress(pk, w.addrVer, w.shVer)
		}
		if got == addr {
			found = true
			if w.watchRedeems != nil {
				delete(w.watchRedeems, hex.EncodeToString(pk))
			}
			continue
		}
		next = append(next, pk)
	}
	if !found {
		return false
	}
	w.watchScripts = next
	return true
}
