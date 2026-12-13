// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"

	"dogego/secp256k1"
	"golang.org/x/crypto/ripemd160"

	"dogego/chain"
)

// BIP44 coin type for Dogecoin (SLIP-44).
const bip44CoinType uint32 = 3

const (
	hardenedFlag           = 0x80000000
	bip44Purpose           = 44
	defaultKeypoolSize     = 100
	keypoolRefillThreshold = defaultKeypoolSize / 2 // Core TopUpKeyPool when pool falls below half target
	maxHDExternalIndex     = 1_000_000
)

// bip44ReceivePath is m/44'/3'/account'/0/index.
func bip44ReceivePath(account, index uint32) []uint32 {
	return []uint32{
		hardenedFlag + bip44Purpose,
		hardenedFlag + bip44CoinType,
		hardenedFlag + account,
		0,
		index,
	}
}

// bip44ChangePath is m/44'/3'/account'/1/index (internal / change).
func bip44ChangePath(account, index uint32) []uint32 {
	return []uint32{
		hardenedFlag + bip44Purpose,
		hardenedFlag + bip44CoinType,
		hardenedFlag + account,
		1,
		index,
	}
}

// bip44NodeTipPath is m/44'/3'/account'/2/index (dedicated public node-tip key; not Receive/Change).
func bip44NodeTipPath(account, index uint32) []uint32 {
	return []uint32{
		hardenedFlag + bip44Purpose,
		hardenedFlag + bip44CoinType,
		hardenedFlag + account,
		2,
		index,
	}
}

type hdDerived struct {
	Index  uint32
	Addr   string
	Script []byte
	Priv   *secp256k1.PrivateKey
}

func deriveHDAt(seed []byte, addrVer byte, path []uint32) (hdDerived, error) {
	return deriveHDAtMode(seed, addrVer, path, false)
}

func deriveHDAtMode(seed []byte, addrVer byte, path []uint32, legacyNonHardened bool) (hdDerived, error) {
	if len(seed) < 16 || len(seed) > 64 {
		return hdDerived{}, fmt.Errorf("hd seed length %d out of range", len(seed))
	}
	ek, err := derivePathMode(seed, path, legacyNonHardened)
	if err != nil {
		return hdDerived{}, err
	}
	addr := p2pkh(addrVer, ek.key.PubKey())
	script := p2pkhScriptFromHash160(addrVer, addr)
	return hdDerived{Addr: addr, Script: script, Priv: ek.key}, nil
}

func p2pkhScriptFromHash160(addrVer byte, addr string) []byte {
	_, h160, err := chain.Base58CheckDecode(addr)
	if err != nil {
		return nil
	}
	pk := append([]byte{0x76, 0xa9, 0x14}, h160[:]...)
	return append(pk, 0x88, 0xac)
}

func p2pkhScriptFromPubkey(addrVer byte, pub *secp256k1.PublicKey) []byte {
	comp := pub.SerializeCompressed()
	h := sha256.Sum256(comp)
	r := ripemd160.New()
	_, _ = r.Write(h[:])
	h160 := r.Sum(nil)
	pk := append([]byte{0x76, 0xa9, 0x14}, h160...)
	return append(pk, 0x88, 0xac)
}

func newHDSeed() ([]byte, error) {
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, err
	}
	return seed[:], nil
}

func (w *Disk) hdEnabled() bool {
	return len(w.hdSeed) >= 16
}

// deriveHD derives path from seed. The primary wallet seed keeps its original
// non-hardened step when that wallet was created before BIP32 was corrected.
func (w *Disk) deriveHD(seed []byte, path []uint32) (hdDerived, error) {
	legacy := w.hdLegacyBIP32 && len(seed) > 0 && bytes.Equal(seed, w.hdSeed)
	return deriveHDAtMode(seed, w.addrVer, path, legacy)
}

// hdPublic is the public half of an HD derivation.
type hdPublic struct {
	Addr   string
	Script []byte
}

// hdScriptLocked returns the P2PKH script for seed/path.
func (w *Disk) hdScriptLocked(seed []byte, path []uint32) ([]byte, error) {
	p, err := w.hdPublicLocked(seed, path)
	return p.Script, err
}

// hdPublicLocked returns the address and script for seed/path, deriving once.
// Script/address listings run on hot paths (UI history rows, block and mempool
// wallet notify) under w.mu; re-deriving every issued key per call held the
// wallet lock long enough to stall block connect. Private keys are never cached.
func (w *Disk) hdPublicLocked(seed []byte, path []uint32) (hdPublic, error) {
	legacy := w.hdLegacyBIP32 && len(seed) > 0 && bytes.Equal(seed, w.hdSeed)
	fp := sha256.Sum256(seed)
	var kb strings.Builder
	kb.Write(fp[:8])
	if legacy {
		kb.WriteByte('L')
	}
	kb.WriteByte(w.addrVer)
	for _, p := range path {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], p)
		kb.Write(b[:])
	}
	key := kb.String()
	if p, ok := w.hdPubCache[key]; ok {
		return p, nil
	}
	d, err := deriveHDAtMode(seed, w.addrVer, path, legacy)
	if err != nil {
		return hdPublic{}, err
	}
	if w.hdPubCache == nil {
		w.hdPubCache = make(map[string]hdPublic)
	}
	p := hdPublic{Addr: d.Addr, Script: d.Script}
	w.hdPubCache[key] = p
	return p, nil
}

func (w *Disk) receivePublicLocked(index uint32) (hdPublic, error) {
	return w.hdPublicLocked(w.hdSeed, bip44ReceivePath(0, index))
}

func (w *Disk) changePublicLocked(index uint32) (hdPublic, error) {
	return w.hdPublicLocked(w.hdSeed, bip44ChangePath(0, index))
}

func (w *Disk) deriveReceive(index uint32) (hdDerived, error) {
	d, err := w.deriveHD(w.hdSeed, bip44ReceivePath(0, index))
	if err != nil {
		return d, err
	}
	d.Index = index
	return d, nil
}

func (w *Disk) deriveChange(index uint32) (hdDerived, error) {
	d, err := w.deriveHD(w.hdSeed, bip44ChangePath(0, index))
	if err != nil {
		return d, err
	}
	d.Index = index
	return d, nil
}

func (w *Disk) deriveNodeTip(index uint32) (hdDerived, error) {
	d, err := w.deriveHD(w.hdSeed, bip44NodeTipPath(0, index))
	if err != nil {
		return d, err
	}
	d.Index = index
	return d, nil
}

func (w *Disk) deriveCheck(index uint32) (hdDerived, error) {
	d, err := w.deriveHD(w.hdSeed, bip44CheckPath(0, index))
	if err != nil {
		return d, err
	}
	d.Index = index
	return d, nil
}

func (w *Disk) deriveMultisig(index uint32) (hdDerived, error) {
	d, err := w.deriveHD(w.hdSeed, bip44MultisigPath(0, index))
	if err != nil {
		return d, err
	}
	d.Index = index
	return d, nil
}

// hdMaxReceiveIndexLocked is the highest allocated BIP44 external index (issued or keypool).
func (w *Disk) hdMaxReceiveIndexLocked() uint32 {
	var max uint32
	if w.hdExternalNext > 1 {
		max = w.hdExternalNext - 1
	}
	for _, idx := range w.hdKeypool {
		if idx > max {
			max = idx
		}
	}
	return max
}

// hdMaxChangeIndexLocked is the highest allocated BIP44 internal (change) index (issued or keypool).
func (w *Disk) hdMaxChangeIndexLocked() uint32 {
	var max uint32
	if w.hdChangeNext > 0 {
		max = w.hdChangeNext - 1
	}
	for _, idx := range w.hdChangeKeypool {
		if idx > max {
			max = idx
		}
	}
	return max
}

func (w *Disk) initHDLocked() error {
	seed, err := newHDSeed()
	if err != nil {
		return err
	}
	w.hdSeed = seed
	w.hdLegacyBIP32 = false
	w.hdBIP32Decided = true
	w.hdChangeNext = 0
	d0, err := w.deriveReceive(0)
	if err != nil {
		return err
	}
	w.priv = d0.Priv
	w.addr = d0.Addr
	w.seedInitialReceiveKeypoolLocked()
	return w.topUpChangeKeypoolLocked(defaultKeypoolSize)
}

// seedInitialReceiveKeypoolLocked fills unused receive indices 1..N-1 and sets
// hdExternalNext past the highest allocated index (index 0 is the default spend key).
func (w *Disk) seedInitialReceiveKeypoolLocked() {
	w.hdKeypool = w.hdKeypool[:0]
	for i := uint32(1); i < defaultKeypoolSize; i++ {
		w.hdKeypool = append(w.hdKeypool, i)
	}
	w.hdExternalNext = defaultKeypoolSize
}

func (w *Disk) loadHDKeypoolCoreIndex(df diskFile) {
	w.hdKeypoolCoreIdx = nil
	if len(df.HDKeypoolCoreIdx) == 0 {
		return
	}
	w.hdKeypoolCoreIdx = make(map[uint32]int64, len(df.HDKeypoolCoreIdx))
	for k, v := range df.HDKeypoolCoreIdx {
		var recv uint32
		if _, err := fmt.Sscanf(k, "%d", &recv); err != nil {
			continue
		}
		w.hdKeypoolCoreIdx[recv] = v
	}
}

func (w *Disk) loadHD(df diskFile) error {
	w.loadHDPubScripts(df.HDPubScripts)
	w.hdScriptsScanned = df.HDScriptsScanned
	// A rescan that ran before change scripts were saved must run again after unlock.
	if w.encrypted && len(w.hdPubScripts) == 0 {
		w.hdScriptsScanned = false
	}
	if df.HDSeedHex == "" {
		if df.WalletFormat == "hd" || df.HDExternalNext > 0 || df.HDChangeNext > 0 || len(df.HDKeypool) > 0 || len(df.HDChangeKeypool) > 0 {
			w.hdExternalNext = df.HDExternalNext
			w.hdDefaultReceiveUsed = df.HDDefaultReceiveUsed
			w.hdChangeNext = df.HDChangeNext
			w.hdKeypool = append(w.hdKeypool[:0], df.HDKeypool...)
			w.hdChangeKeypool = append(w.hdChangeKeypool[:0], df.HDChangeKeypool...)
			w.hdNodeTipEnabled = df.HDNodeTipEnabled
			w.loadHDKeypoolCoreIndex(df)
			w.syncReceiveNextFromPoolLocked()
			w.syncChangeNextFromPoolLocked()
		}
		w.applyDiskBIP32Mode(df.HDBIP32)
		return nil
	}
	seed, err := hex.DecodeString(stringsTrimHex(df.HDSeedHex))
	if err != nil || len(seed) < 16 || len(seed) > 64 {
		return fmt.Errorf("wallet.json: bad hd_seed_hex")
	}
	w.hdSeed = seed
	w.hdExternalNext = df.HDExternalNext
	w.hdDefaultReceiveUsed = df.HDDefaultReceiveUsed
	w.hdChangeNext = df.HDChangeNext
	w.hdKeypool = append(w.hdKeypool[:0], df.HDKeypool...)
	w.hdChangeKeypool = append(w.hdChangeKeypool[:0], df.HDChangeKeypool...)
	w.hdNodeTipEnabled = df.HDNodeTipEnabled
	w.loadHDKeypoolCoreIndex(df)
	w.syncReceiveNextFromPoolLocked()
	w.syncChangeNextFromPoolLocked()
	w.applyDiskBIP32Mode(df.HDBIP32)
	if !w.hdBIP32Decided {
		w.noteBIP32ModeLocked(w.addr)
	}
	// Ensure default spend key matches index 0.
	d0, err := w.deriveReceive(0)
	if err != nil {
		return err
	}
	w.priv = d0.Priv
	w.addr = d0.Addr
	w.refreshHDPubScriptsLocked()
	return nil
}

func (w *Disk) applyDiskBIP32Mode(mode string) {
	switch strings.TrimSpace(mode) {
	case "legacy":
		w.hdLegacyBIP32 = true
		w.hdBIP32Decided = true
	case "standard":
		w.hdLegacyBIP32 = false
		w.hdBIP32Decided = true
	}
}

// noteBIP32ModeLocked chooses the non-hardened step for a seed that was already
// saved. storedAddr is the address currently on the wallet, before this load
// replaces it. A match on the old step keeps that wallet spendable.
func (w *Disk) noteBIP32ModeLocked(storedAddr string) {
	if w.hdBIP32Decided || !w.hdEnabled() {
		return
	}
	legacy, err1 := deriveHDAtMode(w.hdSeed, w.addrVer, bip44ReceivePath(0, 0), true)
	standard, err2 := deriveHDAtMode(w.hdSeed, w.addrVer, bip44ReceivePath(0, 0), false)
	if err1 != nil || err2 != nil {
		return
	}
	w.hdBIP32Decided = true
	w.hdLegacyBIP32 = storedAddr != "" && storedAddr == legacy.Addr && storedAddr != standard.Addr
}

// PreviewMnemonicReceive is the first Dogecoin receive address for a BIP39 phrase:
// m/44'/3'/0'/0/0, compressed P2PKH. Words may be separated by spaces or commas.
// passphrase is the BIP39 passphrase (empty when the phrase has none).
func PreviewMnemonicReceive(mnemonic, passphrase string, addrVer byte) (string, int, error) {
	norm := NormalizeMnemonic(mnemonic)
	words := strings.Fields(norm)
	if err := ValidateMnemonic(norm); err != nil {
		return "", len(words), err
	}
	seed, err := MnemonicToSeed(norm, passphrase)
	if err != nil {
		return "", len(words), err
	}
	d, err := deriveHDAt(seed, addrVer, bip44ReceivePath(0, 0))
	if err != nil {
		return "", len(words), err
	}
	return d.Addr, len(words), nil
}

func (w *Disk) P2PKHVersion() byte {
	return w.addrVer
}

func (w *Disk) loadHDPubScripts(rows []string) {
	w.hdPubScripts = w.hdPubScripts[:0]
	for _, h := range rows {
		h = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(h), "0x"))
		if h == "" {
			continue
		}
		b, err := hex.DecodeString(h)
		if err != nil || len(b) == 0 {
			continue
		}
		w.hdPubScripts = append(w.hdPubScripts, b)
	}
}

// refreshHDPubScriptsLocked stores issued receive and change scriptPubKeys so a
// locked wallet can still see coins paid to them. Caller holds w.mu.
func (w *Disk) refreshHDPubScriptsLocked() {
	if !w.hdEnabled() {
		return
	}
	seen := make(map[string]struct{})
	var next [][]byte
	add := func(script []byte) {
		if len(script) == 0 {
			return
		}
		k := string(script)
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		next = append(next, append([]byte(nil), script...))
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
	if pubScriptsEqual(w.hdPubScripts, next) {
		return
	}
	w.hdPubScripts = next
	w.hdScriptsScanned = false
}

func pubScriptsEqual(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func stringsTrimHex(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(s), "0x"))
	return s
}
