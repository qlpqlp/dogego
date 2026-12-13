// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"encoding/hex"
	"strings"

	"dogego/chain"
	"dogego/secp256k1"
)

// RestoreFromMnemonic adds a BIP39 wallet beside the HD wallet already on this
// node. It establishes an HD wallet only when this file has no key yet.
func (w *Disk) RestoreFromMnemonic(mnemonic, passphrase string) (string, error) {
	if err := w.requireUnlocked(); err != nil {
		return "", err
	}
	seed, err := MnemonicToSeed(mnemonic, passphrase)
	if err != nil {
		return "", err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() && w.priv == nil && len(w.extraPrivHex) == 0 && len(w.importedHD) == 0 {
		w.hdSeed = append(w.hdSeed[:0], seed...)
		w.hdChangeNext = 0
		w.hdChangeKeypool = w.hdChangeKeypool[:0]
		w.seedInitialReceiveKeypoolLocked()
		d0, err := w.deriveReceive(0)
		if err != nil {
			return "", err
		}
		w.priv = d0.Priv
		w.addr = d0.Addr
		if err := w.topUpChangeKeypoolLocked(defaultKeypoolSize); err != nil {
			return "", err
		}
		if err := w.saveLocked(); err != nil {
			return "", err
		}
		return w.addr, nil
	}
	addr, err := w.addMnemonicLocked(seed)
	if err != nil {
		return "", err
	}
	if err := w.saveLocked(); err != nil {
		return "", err
	}
	return addr, nil
}

// ImportBIP38 decrypts a BIP38 key and adds it. The HD wallet and every other key stay.
func (w *Disk) ImportBIP38(encrypted, passphrase string, wifVer, addrVer byte) (string, error) {
	if err := w.requireUnlocked(); err != nil {
		return "", err
	}
	secret, compressed, err := DecryptBIP38(encrypted, passphrase, addrVer)
	if err != nil {
		return "", err
	}
	wif, err := chain.EncodeWIF(secret, wifVer, compressed)
	if err != nil {
		return "", err
	}
	priv, _ := secp256k1.PrivKeyFromBytes(secret)
	addr := p2pkh(addrVer, priv.PubKey())
	if err := w.ImportPrivKey(wif, wifVer, addrVer); err != nil {
		return "", err
	}
	return addr, nil
}

// AddressEntry describes one tracked wallet address for the UI / RPC.
type AddressEntry struct {
	Address            string  `json:"address"`
	HDPath             string  `json:"hdpath,omitempty"`
	IsChange           bool    `json:"ischange,omitempty"`
	Label              string  `json:"label,omitempty"`
	WatchOnly          bool    `json:"watchonly,omitempty"`
	IsCosigner         bool    `json:"cosigner,omitempty"`
	IsKeypool          bool    `json:"iskeypool,omitempty"`
	IsNodeTip          bool    `json:"isnodetip,omitempty"`
	IsFamily           bool    `json:"isfamily,omitempty"`
	IsHDRoot           bool    `json:"ishdroot,omitempty"`
	HDChildren         int     `json:"hd_children,omitempty"`
	IsImported         bool    `json:"isimported,omitempty"`
	HDKeypoolCoreIndex *int64  `json:"hd_keypool_core_index,omitempty"`
	Balance            float64 `json:"balance,omitempty"`
}

// ListAddressEntries returns HD, labeled, watch-only, and cosigner addresses.
func (w *Disk) ListAddressEntries(pkhVer, shVer byte) []AddressEntry {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := make(map[string]AddressEntry)
	add := func(e AddressEntry) {
		e.Address = strings.TrimSpace(e.Address)
		if e.Address == "" {
			return
		}
		if prev, ok := seen[e.Address]; ok {
			if e.Label != "" && prev.Label == "" {
				prev.Label = e.Label
			}
			if e.HDPath != "" && prev.HDPath == "" {
				prev.HDPath = e.HDPath
			}
			prev.WatchOnly = prev.WatchOnly || e.WatchOnly
			prev.IsCosigner = prev.IsCosigner || e.IsCosigner
			prev.IsChange = prev.IsChange || e.IsChange
			prev.IsKeypool = prev.IsKeypool || e.IsKeypool
			prev.IsNodeTip = prev.IsNodeTip || e.IsNodeTip
			prev.IsFamily = prev.IsFamily || e.IsFamily
			prev.IsHDRoot = prev.IsHDRoot || e.IsHDRoot
			prev.IsImported = prev.IsImported || e.IsImported
			if e.HDChildren > prev.HDChildren {
				prev.HDChildren = e.HDChildren
			}
			if e.HDKeypoolCoreIndex != nil && prev.HDKeypoolCoreIndex == nil {
				prev.HDKeypoolCoreIndex = e.HDKeypoolCoreIndex
			}
			seen[e.Address] = prev
			return
		}
		seen[e.Address] = e
	}
	if w.hdEnabled() {
		for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
			if w.receiveRevoked(i) {
				continue
			}
			d, err := w.deriveReceive(i)
			if err != nil {
				continue
			}
			entry := AddressEntry{
				Address: d.Addr,
				HDPath:  formatBIP32Path(bip44ReceivePath(0, i)),
				Label:   w.labels[d.Addr],
			}
			if i == 0 {
				entry.IsHDRoot = true
				entry.HDChildren = w.hdBlockingChildCountLocked()
			}
			for _, k := range w.hdKeypool {
				if k == i {
					entry.IsKeypool = true
					break
				}
			}
			if core, ok := w.hdKeypoolCoreIdx[i]; ok {
				v := core
				entry.HDKeypoolCoreIndex = &v
			}
			add(entry)
		}
		for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
			if w.changeRevoked(i) {
				continue
			}
			d, err := w.deriveChange(i)
			if err != nil {
				continue
			}
			entry := AddressEntry{
				Address:  d.Addr,
				HDPath:   formatBIP32Path(bip44ChangePath(0, i)),
				IsChange: true,
				Label:    w.labels[d.Addr],
			}
			for _, k := range w.hdChangeKeypool {
				if k == i {
					entry.IsKeypool = true
					break
				}
			}
			add(entry)
		}
		if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
			d, err := w.deriveNodeTip(0)
			if err == nil {
				add(AddressEntry{
					Address:   d.Addr,
					HDPath:    formatBIP32Path(bip44NodeTipPath(0, 0)),
					IsNodeTip: true,
					Label:     w.labels[d.Addr],
				})
			}
		}
	} else {
		// The spend seed is sealed while the wallet is locked, but the issued
		// receive and change scripts stay in wallet.json. Show those addresses
		// with their BIP44 paths instead of only the primary receive address.
		for _, e := range w.sealedHDAddressEntriesLocked(pkhVer, shVer) {
			add(e)
		}
		if w.addr != "" {
			add(AddressEntry{Address: w.addr, Label: w.labels[w.addr]})
		}
	}
	for _, m := range w.familyMembers {
		if w.familyRevoked(m.Index) {
			continue
		}
		path := strings.TrimSpace(m.Path)
		if path == "" {
			path = familyPathText(m.Index)
		}
		label := w.labels[m.Address]
		if label == "" {
			label = strings.TrimSpace(m.Name)
		}
		add(AddressEntry{
			Address: m.Address, HDPath: path, IsFamily: true, Label: label,
		})
	}
	for _, r := range w.retained {
		if r.Branch == "family" && w.familyRevoked(r.Index) {
			continue
		}
		label := w.labels[r.Address]
		if label == "" {
			label = r.Label
		}
		add(AddressEntry{Address: r.Address, HDPath: r.Path, Label: label})
	}
	for _, acc := range w.importedHD {
		kids := importedChildCount(acc)
		for i, addr := range acc.Receive {
			if acc.recvRevoked(uint32(i)) {
				continue
			}
			entry := AddressEntry{
				Address: addr, IsImported: true, Label: w.labels[addr],
				HDPath: formatBIP32Path(acc.receivePath(uint32(i))),
			}
			if i == 0 {
				entry.IsHDRoot = true
				entry.HDChildren = kids
			}
			add(entry)
		}
		for i, addr := range acc.Change {
			if acc.chgRevoked(uint32(i)) {
				continue
			}
			add(AddressEntry{
				Address: addr, IsImported: true, IsChange: true, Label: w.labels[addr],
				HDPath: formatBIP32Path(acc.changePath(uint32(i))),
			})
		}
	}
	for _, c := range w.bankChecks {
		label := w.labels[c.Address]
		if label == "" {
			label = strings.TrimSpace(c.Memo)
		}
		if label == "" {
			label = "Check"
		}
		add(AddressEntry{Address: c.Address, HDPath: c.HDPath, Label: label})
	}
	for _, m := range w.multisigs {
		label := w.labels[m.Address]
		if label == "" {
			label = strings.TrimSpace(m.Label)
		}
		add(AddressEntry{Address: m.Address, HDPath: m.OurKeyPath, Label: label})
	}
	for addr, lbl := range w.labels {
		add(AddressEntry{Address: addr, Label: lbl})
	}
	for _, pk := range w.watchScripts {
		addr := chain.ScriptPubKeyAddress(pk, pkhVer, shVer)
		add(AddressEntry{Address: addr, WatchOnly: true, Label: w.labels[addr]})
	}
	// Imported private keys are sealed while the wallet is locked; their public
	// scripts stay, so imported addresses stay listed beside the coins they hold.
	for _, pk := range w.importedPubScripts {
		addr := chain.ScriptPubKeyAddress(pk, pkhVer, shVer)
		add(AddressEntry{Address: addr, IsImported: true, Label: w.labels[addr]})
	}
	for _, hexKey := range w.extraPrivHex {
		raw, err := hex.DecodeString(strings.TrimSpace(hexKey))
		if err != nil || len(raw) != 32 {
			continue
		}
		priv, pub := secp256k1.PrivKeyFromBytes(raw)
		if priv == nil || pub == nil {
			continue
		}
		addr := p2pkh(w.addrVer, pub)
		add(AddressEntry{Address: addr, IsCosigner: true, Label: w.labels[addr]})
	}
	bal := map[string]int64{}
	for _, c := range w.ownedCoins {
		if c.Address == "" || c.Value == 0 {
			continue
		}
		bal[c.Address] += c.Value
	}
	out := make([]AddressEntry, 0, len(seen))
	for _, e := range seen {
		if v := bal[e.Address]; v != 0 {
			e.Balance = float64(v) / 1e8
		}
		out = append(out, e)
	}
	SortAddressEntries(out)
	return out
}

// sealedHDAddressEntriesLocked rebuilds the receive and change address book from
// the public scripts saved before the seed was sealed. Caller holds w.mu.
// Script order matches refreshHDPubScriptsLocked: receive indexes, then change
// indexes, then the node-tip key.
func (w *Disk) sealedHDAddressEntriesLocked(pkhVer, shVer byte) []AddressEntry {
	if len(w.hdPubScripts) == 0 {
		return nil
	}
	type slot struct {
		path    string
		change  bool
		nodeTip bool
		keypool bool
		core    *int64
	}
	var slots []slot
	for i := uint32(0); i <= w.hdMaxReceiveIndexLocked(); i++ {
		if w.receiveRevoked(i) {
			continue
		}
		s := slot{path: formatBIP32Path(bip44ReceivePath(0, i))}
		for _, k := range w.hdKeypool {
			if k == i {
				s.keypool = true
				break
			}
		}
		if core, ok := w.hdKeypoolCoreIdx[i]; ok {
			v := core
			s.core = &v
		}
		slots = append(slots, s)
	}
	for i := uint32(0); i <= w.hdMaxChangeIndexLocked(); i++ {
		if w.changeRevoked(i) {
			continue
		}
		s := slot{path: formatBIP32Path(bip44ChangePath(0, i)), change: true}
		for _, k := range w.hdChangeKeypool {
			if k == i {
				s.keypool = true
				break
			}
		}
		slots = append(slots, s)
	}
	if w.hdNodeTipEnabled && !w.hdNodeTipRevoked {
		slots = append(slots, slot{path: formatBIP32Path(bip44NodeTipPath(0, 0)), nodeTip: true})
	}
	// Public counters are omitted once the seed is sealed and a locked save
	// rewrites wallet.json. The issued scripts stay in order: receive index 0,
	// then change indexes. Label that layout instead of dropping the paths.
	if len(slots) != len(w.hdPubScripts) && sealedScriptsAreReceiveZeroPlusChange(w) {
		slots = slots[:0]
		slots = append(slots, slot{path: formatBIP32Path(bip44ReceivePath(0, 0))})
		for i := 1; i < len(w.hdPubScripts); i++ {
			slots = append(slots, slot{
				path:   formatBIP32Path(bip44ChangePath(0, uint32(i-1))),
				change: true,
			})
		}
	}
	out := make([]AddressEntry, 0, len(w.hdPubScripts))
	if len(slots) == len(w.hdPubScripts) {
		for i, pk := range w.hdPubScripts {
			addr := chain.ScriptPubKeyAddress(pk, pkhVer, shVer)
			if addr == "" {
				continue
			}
			s := slots[i]
			out = append(out, AddressEntry{
				Address: addr, HDPath: s.path, IsChange: s.change, IsNodeTip: s.nodeTip,
				IsKeypool: s.keypool, HDKeypoolCoreIndex: s.core, Label: w.labels[addr],
			})
		}
		return out
	}
	for _, pk := range w.hdPubScripts {
		addr := chain.ScriptPubKeyAddress(pk, pkhVer, shVer)
		if addr == "" {
			continue
		}
		out = append(out, AddressEntry{Address: addr, Label: w.labels[addr]})
	}
	return out
}

// sealedScriptsAreReceiveZeroPlusChange reports the layout left when HD
// counters were not written on a locked save: script 0 is the primary receive
// address and every later script is the next change address.
func sealedScriptsAreReceiveZeroPlusChange(w *Disk) bool {
	if w == nil || w.hdNodeTipEnabled || len(w.hdPubScripts) < 2 || w.addr == "" {
		return false
	}
	if w.hdExternalNext > 1 || w.hdChangeNext > 0 || len(w.hdKeypool) > 0 || len(w.hdChangeKeypool) > 0 {
		return false
	}
	first := chain.ScriptPubKeyAddress(w.hdPubScripts[0], w.addrVer, 0)
	return first != "" && first == w.addr
}
