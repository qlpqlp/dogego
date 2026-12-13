// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"dogego/secp256k1"

	"dogego/chain"
)

func formatBIP32Path(path []uint32) string {
	parts := []string{"m"}
	for _, p := range path {
		if p >= hardenedFlag {
			parts = append(parts, strconv.FormatUint(uint64(p-hardenedFlag), 10)+"'")
		} else {
			parts = append(parts, strconv.FormatUint(uint64(p), 10))
		}
	}
	return strings.Join(parts, "/")
}

// AddressHDPath returns Core-shaped hdkeypath and ischange for a known HD address.
func (w *Disk) AddressHDPath(addr string) (hdpath string, ischange bool, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", false, false
	}
	if !w.hdEnabled() || w.priv == nil {
		for _, r := range w.retained {
			if r.Address == addr && !(r.Branch == "family" && w.familyRevoked(r.Index)) {
				return r.Path, false, r.Path != ""
			}
		}
		for _, acc := range w.importedHD {
			for i, got := range acc.Receive {
				if got == addr && !acc.recvRevoked(uint32(i)) {
					return formatBIP32Path(acc.receivePath(uint32(i))), false, true
				}
			}
			for i, got := range acc.Change {
				if got == addr && !acc.chgRevoked(uint32(i)) {
					return formatBIP32Path(acc.changePath(uint32(i))), true, true
				}
			}
		}
		return "", false, false
	}
	for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
		if w.receiveRevoked(i) {
			continue
		}
		d, err := w.receivePublicLocked(i)
		if err != nil || d.Addr != addr {
			continue
		}
		return formatBIP32Path(bip44ReceivePath(0, i)), false, true
	}
	for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
		if w.changeRevoked(i) {
			continue
		}
		d, err := w.changePublicLocked(i)
		if err != nil || d.Addr != addr {
			continue
		}
		return formatBIP32Path(bip44ChangePath(0, i)), true, true
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		d, err := w.deriveNodeTip(0)
		if err == nil && d.Addr == addr {
			return formatBIP32Path(bip44NodeTipPath(0, 0)), false, true
		}
	}
	for _, r := range w.retained {
		if r.Address == addr && !(r.Branch == "family" && w.familyRevoked(r.Index)) {
			return r.Path, false, r.Path != ""
		}
	}
	for _, acc := range w.importedHD {
		for i, got := range acc.Receive {
			if got == addr && !acc.recvRevoked(uint32(i)) {
				return formatBIP32Path(acc.receivePath(uint32(i))), false, true
			}
		}
		for i, got := range acc.Change {
			if got == addr && !acc.chgRevoked(uint32(i)) {
				return formatBIP32Path(acc.changePath(uint32(i))), true, true
			}
		}
	}
	return "", false, false
}

// IsNodeTipAddress reports whether addr is the dedicated node-tip HD key.
func (w *Disk) IsNodeTipAddress(addr string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() || !w.hdNodeTipEnabled || w.priv == nil {
		return false
	}
	addr = strings.TrimSpace(addr)
	d, err := w.deriveNodeTip(0)
	return err == nil && d.Addr == addr
}

// PeekReceiveAddress returns the next reserved keypool receive address without consuming it (Core getaccountaddress).
func (w *Disk) PeekReceiveAddress() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		return w.addr
	}
	if w.priv == nil {
		return w.addr
	}
	if len(w.hdKeypool) > 0 {
		if d, err := w.deriveReceive(w.hdKeypool[0]); err == nil {
			return d.Addr
		}
	}
	return w.addr
}

// ConsumeReceiveKeypoolAddress removes addr from the unused receive keypool when present
// (Core-style: a payment to a reserved keypool address marks that key used).
func (w *Disk) ConsumeReceiveKeypoolAddress(addr string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	changed, err := w.consumeReceiveKeypoolAddressLocked(addr)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return w.saveLocked()
}

func (w *Disk) consumeKeypoolFromScannedLocked(rows []ScannedTx) error {
	for _, r := range rows {
		if r.Category != "receive" || strings.TrimSpace(r.Address) == "" {
			continue
		}
		if _, err := w.consumeReceiveKeypoolAddressLocked(r.Address); err != nil {
			return err
		}
	}
	return nil
}

func (w *Disk) consumeReceiveKeypoolAddressLocked(addr string) (bool, error) {
	addr = strings.TrimSpace(addr)
	// A locked wallet has no spend seed, but the receive chain and its public
	// scripts are still on disk. Payments must retire the QR without an unlock.
	if addr == "" || (!w.hdEnabled() && !w.hdReceiveKeypoolTracked()) {
		return false, nil
	}
	changed := false
	// Index 0 is the address Receive shows first. It is not in the keypool.
	// A payment retires it so the next derived receive address is shown.
	if addr == strings.TrimSpace(w.addr) && !w.hdDefaultReceiveUsed {
		w.hdDefaultReceiveUsed = true
		changed = true
	}
	idx, ok := w.receiveIndexForAddressLocked(addr)
	if !ok {
		return changed, nil
	}
	found := -1
	for i, k := range w.hdKeypool {
		if k == idx {
			found = i
			break
		}
	}
	if found < 0 {
		return changed, nil
	}
	w.hdKeypool = append(w.hdKeypool[:found], w.hdKeypool[found+1:]...)
	if err := w.ensureKeypoolLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// CurrentReceiveAddress is the address Receive should show: the first HD receive
// key that has not been paid. A payment to it advances to the next derived key.
func (w *Disk) CurrentReceiveAddress() string {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.currentReceiveAddressLocked()
}

func (w *Disk) currentReceiveAddressLocked() string {
	if strings.TrimSpace(w.addr) == "" {
		return w.addr
	}
	if !w.hdEnabled() && !w.hdReceiveKeypoolTracked() {
		return w.addr
	}
	if !w.hdDefaultReceiveUsed {
		if !w.receiveAddressSeenLocked(w.addr) {
			return w.addr
		}
		// Remember the payment so a later spend does not put this address back on Receive.
		w.hdDefaultReceiveUsed = true
		_ = w.saveLocked()
	}
	if addr := w.pooledReceiveAddressLocked(); addr != "" {
		return addr
	}
	return w.addr
}

// pooledReceiveAddressLocked is the next unused receive key. The spend seed is
// used when it is loaded. A locked wallet uses the public script saved for that
// keypool index.
func (w *Disk) pooledReceiveAddressLocked() string {
	if len(w.hdKeypool) == 0 {
		return ""
	}
	idx := w.hdKeypool[0]
	if d, err := w.deriveReceive(idx); err == nil && d.Addr != "" {
		return d.Addr
	}
	if int(idx) < len(w.hdPubScripts) {
		if a := chain.ScriptPubKeyAddress(w.hdPubScripts[idx], w.addrVer, 0); a != "" && a != w.addr {
			return a
		}
	}
	return ""
}

// IsReceiveChainAddress reports whether addr is an HD receive key for this wallet.
// Change keys are false. A locked wallet matches saved public scripts.
func (w *Disk) IsReceiveChainAddress(addr string) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	if addr == strings.TrimSpace(w.addr) {
		return true
	}
	_, ok := w.receiveIndexForAddressLocked(addr)
	return ok
}

func (w *Disk) receiveAddressSeenLocked(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	for _, tx := range w.scannedTx {
		if tx.Category == "receive" && tx.Address == addr && tx.AmountKoinu > 0 {
			return true
		}
	}
	ver := w.pkhVer
	if ver == 0 {
		ver = w.addrVer
	}
	for _, c := range w.ownedCoins {
		if c.Value <= 0 {
			continue
		}
		if c.Address == addr {
			return true
		}
		if c.Address == "" && len(c.PkScript) > 0 && chain.ScriptPubKeyAddress(c.PkScript, ver, w.shVer) == addr {
			return true
		}
	}
	return false
}

// RetirePaidReceiveAddresses marks receive keys that have been paid so Receive
// moves to the next derived address. Change outputs are ignored because they
// are not on the receive chain. Nothing is saved when none of the addresses match.
func (w *Disk) RetirePaidReceiveAddresses(addrs []string) error {
	if w == nil || len(addrs) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := false
	for _, addr := range addrs {
		ok, err := w.consumeReceiveKeypoolAddressLocked(addr)
		if err != nil {
			return err
		}
		if ok {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return w.saveLocked()
}

// DefaultAddress returns the primary P2PKH address (BIP44 index 0 when HD is enabled).
func (w *Disk) DefaultAddress() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.addr
}

// NewReceiveAddress returns a fresh BIP44 receive address (Core getnewaddress).
// A locked wallet still hands out an address already in the public keypool.
// Filling that pool needs the spend seed, so an empty pool asks for unlock.
func (w *Disk) NewReceiveAddress() (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.encrypted && !w.isUnlockedLocked() {
		return w.issueLockedReceiveAddressLocked()
	}
	if !w.hdEnabled() {
		if w.addr == "" {
			return "", fmt.Errorf("no key")
		}
		return w.addr, nil
	}
	if len(w.hdKeypool) == 0 {
		if err := w.topUpKeypoolLocked(defaultKeypoolSize); err != nil {
			return "", err
		}
		if err := w.saveLocked(); err != nil {
			return "", err
		}
	}
	idx := w.hdKeypool[0]
	w.hdKeypool = w.hdKeypool[1:]
	d, err := w.deriveReceive(idx)
	if err != nil {
		return "", err
	}
	if err := w.ensureKeypoolLocked(); err != nil {
		return "", err
	}
	return d.Addr, w.saveLocked()
}

// issueLockedReceiveAddressLocked returns the next public keypool address.
// Caller holds w.mu. Core getnewaddress does this without the spend key.
func (w *Disk) issueLockedReceiveAddressLocked() (string, error) {
	if len(w.hdKeypool) == 0 {
		return "", ErrWalletLocked
	}
	idx := w.hdKeypool[0]
	if int(idx) >= len(w.hdPubScripts) {
		return "", ErrWalletLocked
	}
	addr := chain.ScriptPubKeyAddress(w.hdPubScripts[idx], w.addrVer, 0)
	if addr == "" {
		return "", ErrWalletLocked
	}
	w.hdKeypool = append([]uint32(nil), w.hdKeypool[1:]...)
	if err := w.saveLocked(); err != nil {
		return "", err
	}
	return addr, nil
}

// DeriveReceiveMaterial returns the compressed pubkey and private key for BIP44 receive index.
// Used by wallet.dat pool-replay tests and migration tooling.
func (w *Disk) DeriveReceiveMaterial(index uint32) (pubCompressed []byte, priv *secp256k1.PrivateKey, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() || w.priv == nil {
		return nil, nil, fmt.Errorf("hd wallet required")
	}
	d, err := w.deriveReceive(index)
	if err != nil {
		return nil, nil, err
	}
	return d.Priv.PubKey().SerializeCompressed(), d.Priv, nil
}

// PeekChangeAddress returns the next reserved change keypool address without consuming it.
func (w *Disk) PeekChangeAddress() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		return w.addr
	}
	if w.priv == nil {
		return w.addr
	}
	if len(w.hdChangeKeypool) == 0 {
		_ = w.topUpChangeKeypoolLocked(defaultKeypoolSize)
	}
	if len(w.hdChangeKeypool) > 0 {
		if d, err := w.deriveChange(w.hdChangeKeypool[0]); err == nil {
			return d.Addr
		}
	}
	return w.addr
}

// CommitChangeAddress consumes the keypool slot when addr is the peeked change address (after fund adds change).
func (w *Disk) CommitChangeAddress(addr string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() || w.priv == nil {
		return nil
	}
	addr = strings.TrimSpace(addr)
	if len(w.hdChangeKeypool) == 0 {
		return nil
	}
	d, err := w.deriveChange(w.hdChangeKeypool[0])
	if err != nil || d.Addr != addr {
		return nil
	}
	w.hdChangeKeypool = w.hdChangeKeypool[1:]
	if err := w.ensureChangeKeypoolLocked(); err != nil {
		return err
	}
	return w.saveLocked()
}

// NewChangeAddress returns a fresh BIP44 change address (internal chain).
func (w *Disk) NewChangeAddress() (string, error) {
	if err := w.requireUnlocked(); err != nil {
		return "", err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		return w.addr, nil
	}
	if len(w.hdChangeKeypool) == 0 {
		if err := w.topUpChangeKeypoolLocked(defaultKeypoolSize); err != nil {
			return "", err
		}
	}
	idx := w.hdChangeKeypool[0]
	w.hdChangeKeypool = w.hdChangeKeypool[1:]
	d, err := w.deriveChange(idx)
	if err != nil {
		return "", err
	}
	if err := w.ensureChangeKeypoolLocked(); err != nil {
		return "", err
	}
	return d.Addr, w.saveLocked()
}

// KeypoolRefill fills receive and change keypools up to newSize (Core TopUpKeyPool /
// keypoolrefill). When the pool is already at or above the target, it is a no-op.
func (w *Disk) KeypoolRefill(newSize int) error {
	if err := w.requireUnlocked(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		return nil
	}
	if newSize <= 0 {
		newSize = defaultKeypoolSize
	}
	w.syncReceiveNextFromPoolLocked()
	w.syncChangeNextFromPoolLocked()
	if need := newSize - len(w.hdKeypool); need > 0 {
		if err := w.topUpKeypoolLocked(need); err != nil {
			return err
		}
	}
	if need := newSize - len(w.hdChangeKeypool); need > 0 {
		if err := w.topUpChangeKeypoolLocked(need); err != nil {
			return err
		}
	}
	return w.saveLocked()
}

func (w *Disk) syncReceiveNextFromPoolLocked() {
	if w.hdExternalNext == 0 {
		w.hdExternalNext = 1
	}
	for _, idx := range w.hdKeypool {
		if idx >= w.hdExternalNext {
			w.hdExternalNext = idx + 1
		}
	}
}

func (w *Disk) syncChangeNextFromPoolLocked() {
	for _, idx := range w.hdChangeKeypool {
		if idx >= w.hdChangeNext {
			w.hdChangeNext = idx + 1
		}
	}
}

func (w *Disk) topUpKeypoolLocked(count int) error {
	w.syncReceiveNextFromPoolLocked()
	if w.hdExternalNext+uint32(count) > maxHDExternalIndex {
		return fmt.Errorf("hd external index cap exceeded")
	}
	for i := 0; i < count; i++ {
		idx := w.hdExternalNext
		w.hdExternalNext++
		w.hdKeypool = append(w.hdKeypool, idx)
	}
	return nil
}

// ensureKeypoolLocked tops up the receive keypool when it drops below Core's half-target watermark.
func (w *Disk) ensureKeypoolLocked() error {
	if !w.hdReceiveKeypoolTracked() {
		return nil
	}
	if len(w.hdKeypool) >= keypoolRefillThreshold {
		return nil
	}
	need := defaultKeypoolSize - len(w.hdKeypool)
	if need <= 0 {
		return nil
	}
	return w.topUpKeypoolLocked(need)
}

func (w *Disk) topUpChangeKeypoolLocked(count int) error {
	w.syncChangeNextFromPoolLocked()
	if w.hdChangeNext+uint32(count) > maxHDExternalIndex {
		return fmt.Errorf("hd change index cap exceeded")
	}
	for i := 0; i < count; i++ {
		idx := w.hdChangeNext
		w.hdChangeNext++
		w.hdChangeKeypool = append(w.hdChangeKeypool, idx)
	}
	return nil
}

func (w *Disk) ensureChangeKeypoolLocked() error {
	if !w.hdChangeKeypoolTracked() {
		return nil
	}
	if len(w.hdChangeKeypool) >= keypoolRefillThreshold {
		return nil
	}
	need := defaultKeypoolSize - len(w.hdChangeKeypool)
	if need <= 0 {
		return nil
	}
	return w.topUpChangeKeypoolLocked(need)
}

func (w *Disk) hdReceiveKeypoolTracked() bool {
	return w.hdExternalNext > 0 || len(w.hdKeypool) > 0
}

func (w *Disk) hdChangeKeypoolTracked() bool {
	return w.hdChangeNext > 0 || len(w.hdChangeKeypool) > 0
}

// EnsureKeypoolOnLoad refills depleted HD receive/change keypools after startup (Core keypool top-up).
func (w *Disk) EnsureKeypoolOnLoad() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	beforeRecv := len(w.hdKeypool)
	beforeChg := len(w.hdChangeKeypool)
	if err := w.ensureKeypoolLocked(); err != nil {
		return err
	}
	if err := w.ensureChangeKeypoolLocked(); err != nil {
		return err
	}
	if len(w.hdKeypool) > beforeRecv || len(w.hdChangeKeypool) > beforeChg {
		return w.saveLocked()
	}
	return nil
}

// SpendScripts returns P2PKH scripts for all issued receive + change indices (UTXO scan / fund).
func (w *Disk) SpendScripts() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		scripts := w.spendScriptsLocked()
		out := make([][]byte, 0, len(scripts))
		for _, s := range scripts {
			out = append(out, append([]byte(nil), s...))
		}
		return out
	}
	seen := make(map[string]struct{})
	var out [][]byte
	add := func(script []byte) {
		if len(script) == 0 {
			return
		}
		k := string(script)
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, append([]byte(nil), script...))
	}
	for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
		if w.receiveRevoked(i) {
			continue
		}
		if s, err := w.hdScriptLocked(w.hdSeed, bip44ReceivePath(0, i)); err == nil {
			add(s)
		}
	}
	for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
		if w.changeRevoked(i) {
			continue
		}
		if s, err := w.hdScriptLocked(w.hdSeed, bip44ChangePath(0, i)); err == nil {
			add(s)
		}
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		if s, err := w.hdScriptLocked(w.hdSeed, bip44NodeTipPath(0, 0)); err == nil {
			add(s)
		}
	}
	for _, m := range w.familyMembers {
		if !m.SpendUnlocked || w.familyRevoked(m.Index) {
			continue
		}
		if s, err := w.hdScriptLocked(w.hdSeed, bip44FamilyPath(0, m.Index)); err == nil {
			add(s)
		}
	}
	return w.appendKeptScriptsLocked(out)
}

func (w *Disk) privKeyFromExtraImportsLocked(addr string) *secp256k1.PrivateKey {
	for _, hexKey := range w.extraPrivHex {
		secret, err := hex.DecodeString(strings.TrimSpace(hexKey))
		if err != nil || len(secret) != 32 {
			continue
		}
		priv, _ := secp256k1.PrivKeyFromBytes(secret)
		if p2pkh(w.addrVer, priv.PubKey()) == addr {
			return priv
		}
	}
	return nil
}

// PrivKeyForAddress returns the private key for a known HD or legacy address.
func (w *Disk) PrivKeyForAddress(addr string) (*secp256k1.PrivateKey, error) {
	if err := w.requireUnlocked(); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	addr = strings.TrimSpace(addr)
	if addr == w.addr && w.priv != nil {
		return w.priv, nil
	}
	if !w.hdEnabled() {
		if priv := w.privKeyFromExtraImportsLocked(addr); priv != nil {
			return priv, nil
		}
		if priv, err := w.privKeyImportedLocked(addr); priv != nil || err != nil {
			return priv, err
		}
		return nil, fmt.Errorf("address not in wallet")
	}
	if priv := w.privKeyFromExtraImportsLocked(addr); priv != nil {
		return priv, nil
	}
	for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
		if w.receiveRevoked(i) {
			continue
		}
		if p, err := w.receivePublicLocked(i); err != nil || p.Addr != addr {
			continue
		}
		d, err := w.deriveReceive(i)
		if err != nil {
			return nil, err
		}
		return d.Priv, nil
	}
	for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
		if w.changeRevoked(i) {
			continue
		}
		if p, err := w.changePublicLocked(i); err != nil || p.Addr != addr {
			continue
		}
		d, err := w.deriveChange(i)
		if err != nil {
			return nil, err
		}
		return d.Priv, nil
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		if d, err := w.deriveNodeTip(0); err == nil && d.Addr == addr {
			return d.Priv, nil
		}
	}
	if priv, err := w.privKeyRetainedLocked(addr); priv != nil || err != nil {
		return priv, err
	}
	if priv, err := w.privKeyImportedLocked(addr); priv != nil || err != nil {
		return priv, err
	}
	for _, m := range w.familyMembers {
		if m.Address != addr || w.familyRevoked(m.Index) {
			continue
		}
		if !m.SpendUnlocked {
			return nil, fmt.Errorf("family coins are locked")
		}
		d, err := w.deriveHD(w.hdSeed, bip44FamilyPath(0, m.Index))
		if err != nil {
			return nil, err
		}
		if d.Addr == addr {
			return d.Priv, nil
		}
	}
	return nil, fmt.Errorf("address not in wallet")
}

func (w *Disk) hdOwnsScriptLocked(script []byte) bool {
	for _, s := range w.spendScriptsLocked() {
		if bytes.Equal(script, s) {
			return true
		}
	}
	return false
}

func (w *Disk) spendScriptsLocked() [][]byte {
	if !w.hdEnabled() {
		var out [][]byte
		if s := w.p2pkhScriptLocked(); len(s) > 0 {
			out = append(out, s)
		}
		seen := make(map[string]struct{}, len(out)+len(w.hdPubScripts))
		for _, s := range out {
			seen[string(s)] = struct{}{}
		}
		for _, pk := range w.hdPubScripts {
			if len(pk) == 0 {
				continue
			}
			if _, ok := seen[string(pk)]; ok {
				continue
			}
			seen[string(pk)] = struct{}{}
			out = append(out, pk)
		}
		return w.appendKeptScriptsLocked(out)
	}
	var out [][]byte
	for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
		if w.receiveRevoked(i) {
			continue
		}
		if s, err := w.hdScriptLocked(w.hdSeed, bip44ReceivePath(0, i)); err == nil {
			out = append(out, s)
		}
	}
	for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
		if w.changeRevoked(i) {
			continue
		}
		if s, err := w.hdScriptLocked(w.hdSeed, bip44ChangePath(0, i)); err == nil {
			out = append(out, s)
		}
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		if s, err := w.hdScriptLocked(w.hdSeed, bip44NodeTipPath(0, 0)); err == nil {
			out = append(out, s)
		}
	}
	for _, m := range w.familyMembers {
		if !m.SpendUnlocked || w.familyRevoked(m.Index) {
			continue
		}
		if s, err := w.hdScriptLocked(w.hdSeed, bip44FamilyPath(0, m.Index)); err == nil {
			out = append(out, s)
		}
	}
	return w.appendKeptScriptsLocked(out)
}

// ContainsAddress reports whether addr is a known spend: HD receive/change,
// an imported loose key, or the default address. The public script is enough.
// The secret may still be sealed until the wallet is unlocked.
func (w *Disk) ContainsAddress(addr string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	if addr == w.addr {
		return true
	}
	if _, ok := w.labels[addr]; ok {
		return true
	}
	for _, r := range w.retained {
		if r.Address == addr && !(r.Branch == "family" && w.familyRevoked(r.Index)) {
			return true
		}
	}
	for _, acc := range w.importedHD {
		for i, got := range acc.Receive {
			if got == addr && !acc.recvRevoked(uint32(i)) {
				return true
			}
		}
		for i, got := range acc.Change {
			if got == addr && !acc.chgRevoked(uint32(i)) {
				return true
			}
		}
	}
	// Loose keys from wallet.dat live in imported_pub_scripts. The secret is
	// sealed while the wallet is locked, but the script stays, so the address
	// is still this wallet's. dumpprivkey uses this check before it unlocks.
	for _, pk := range w.importedPubScripts {
		if chain.ScriptPubKeyAddress(pk, w.addrVer, 0) == addr {
			return true
		}
	}
	if !w.hdEnabled() {
		return false
	}
	for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
		if w.receiveRevoked(i) {
			continue
		}
		if d, err := w.receivePublicLocked(i); err == nil && d.Addr == addr {
			return true
		}
	}
	for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
		if w.changeRevoked(i) {
			continue
		}
		if d, err := w.changePublicLocked(i); err == nil && d.Addr == addr {
			return true
		}
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		if d, err := w.hdPublicLocked(w.hdSeed, bip44NodeTipPath(0, 0)); err == nil && d.Addr == addr {
			return true
		}
	}
	for _, m := range w.familyMembers {
		if m.Address == addr && !w.familyRevoked(m.Index) {
			return true
		}
	}
	return false
}

// KeypoolSize returns unused BIP44 receive indices reserved for getnewaddress.
func (w *Disk) KeypoolSize() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.hdKeypool)
}

// ChangeKeypoolSize returns unused BIP44 change indices reserved for getrawchangeaddress.
func (w *Disk) ChangeKeypoolSize() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.hdChangeKeypool)
}

// KnownAddresses returns all tracked addresses (HD issued, watch-only, labeled).
func (w *Disk) KnownAddresses(pkhVer, shVer byte) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := make(map[string]struct{})
	var out []string
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		if _, ok := seen[addr]; ok {
			return
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	add(w.addr)
	if w.hdEnabled() && w.priv != nil {
		for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
			if w.receiveRevoked(i) {
				continue
			}
			if d, err := w.receivePublicLocked(i); err == nil {
				add(d.Addr)
			}
		}
		for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
			if w.changeRevoked(i) {
				continue
			}
			if d, err := w.changePublicLocked(i); err == nil {
				add(d.Addr)
			}
		}
		if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
			if d, err := w.hdPublicLocked(w.hdSeed, bip44NodeTipPath(0, 0)); err == nil {
				add(d.Addr)
			}
		}
		for _, m := range w.familyMembers {
			if !w.familyRevoked(m.Index) {
				add(m.Address)
			}
		}
	}
	for _, r := range w.retained {
		if r.Branch == "family" && w.familyRevoked(r.Index) {
			continue
		}
		add(r.Address)
	}
	for _, acc := range w.importedHD {
		for i, addr := range acc.Receive {
			if !acc.recvRevoked(uint32(i)) {
				add(addr)
			}
		}
		for i, addr := range acc.Change {
			if !acc.chgRevoked(uint32(i)) {
				add(addr)
			}
		}
	}
	for addr := range w.labels {
		add(addr)
	}
	for _, pk := range w.watchScripts {
		add(chain.ScriptPubKeyAddress(pk, pkhVer, shVer))
	}
	for _, pk := range w.importedPubScripts {
		add(chain.ScriptPubKeyAddress(pk, pkhVer, shVer))
	}
	return out
}

// HDEnabled reports BIP44 HD derivation (wallet.json hd_seed_hex).
func (w *Disk) HDEnabled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hdEnabled()
}

// HDSeedIDHex returns Core-shaped hdseedid (SHA256 of the BIP32 seed) when keys are loaded.
func (w *Disk) HDSeedIDHex() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.hdSeed) < 16 {
		return ""
	}
	h := sha256.Sum256(w.hdSeed)
	return hex.EncodeToString(h[:])
}

// MasterKeyFingerprint returns the BIP32 master key fingerprint when HD is enabled.
func (w *Disk) MasterKeyFingerprint() (uint32, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		return 0, false
	}
	fp, err := MasterKeyFingerprint(w.hdSeed)
	if err != nil {
		return 0, false
	}
	return fp, true
}

// CompressedPubKeyForAddress returns the compressed secp256k1 pubkey for a known wallet address.
func (w *Disk) CompressedPubKeyForAddress(addr string) ([]byte, bool) {
	priv, err := w.PrivKeyForAddress(addr)
	if err != nil || priv == nil {
		return nil, false
	}
	return priv.PubKey().SerializeCompressed(), true
}
