// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"dogego/chain"
	"dogego/consensus"
	"dogego/secp256k1"
)

// FamilyMember is a DogecoinWallet.org child activated by a QR of this wallet's derived xprv.
// The private key is not stored. It is derived from the HD seed while the wallet is unlocked.
// SpendUnlocked is false by default, so the parent cannot spend coins at this address until
// someone unlocks those UTXOs on the Family Mode page.
type FamilyMember struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Index         uint32 `json:"index"`
	Address       string `json:"address"`
	Path          string `json:"path"`
	Created       int64  `json:"created"`
	SpendUnlocked bool   `json:"spend_unlocked,omitempty"`
}

// FamilyActivation is the QR payload DogecoinWallet.org scans to enable a family member.
type FamilyActivation struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Path    string `json:"path"`
	Xprv    string `json:"xprv"`
}

// BankCheck is a time-locked P2SH check. The cash-out key is returned to the caller
// and kept with the wallet secrets. It is not a chain transaction.
type BankCheck struct {
	ID            string  `json:"id"`
	PayTo         string  `json:"pay_to"`
	Amount        float64 `json:"amount"`
	UnlockUnix    int64   `json:"unlock_unix"`
	ExpireUnix    int64   `json:"expire_unix,omitempty"`
	Memo          string  `json:"memo,omitempty"`
	Address       string  `json:"address"`
	RedeemHex     string  `json:"redeem_hex"`
	HDIndex       uint32  `json:"hd_index,omitempty"`
	HDPath        string  `json:"hd_path,omitempty"`
	CashoutWIF    string  `json:"cashout_wif,omitempty"`
	CashoutLocked bool    `json:"cashout_locked,omitempty"`
	TxID          string  `json:"txid,omitempty"`
	Status        string  `json:"status"`
	Created       int64   `json:"created"`
}

type bankCheckDisk struct {
	ID            string  `json:"id"`
	PayTo         string  `json:"pay_to"`
	Amount        float64 `json:"amount"`
	UnlockUnix    int64   `json:"unlock_unix"`
	ExpireUnix    int64   `json:"expire_unix,omitempty"`
	Memo          string  `json:"memo,omitempty"`
	Address       string  `json:"address"`
	RedeemHex     string  `json:"redeem_hex"`
	HDIndex       uint32  `json:"hd_index,omitempty"`
	HDPath        string  `json:"hd_path,omitempty"`
	CashoutKeyHex string  `json:"cashout_key_hex,omitempty"`
	TxID          string  `json:"txid,omitempty"`
	Status        string  `json:"status"`
	Created       int64   `json:"created"`
}

// MultisigWallet is an n-of-m P2SH address this node watches.
type MultisigWallet struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	NRequired   int      `json:"n_required"`
	M           int      `json:"m"`
	Address     string   `json:"address"`
	RedeemHex   string   `json:"redeem_hex"`
	PubKeys     []string `json:"pubkeys"`
	OurKeyIndex *uint32  `json:"our_key_index,omitempty"`
	OurKeyPath  string   `json:"our_key_path,omitempty"`
	Created     int64    `json:"created"`
}

// CheckDraft is the form for a new bank check.
type CheckDraft struct {
	PayTo      string
	Amount     float64
	UnlockUnix int64
	ExpireUnix int64
	Memo       string
}

func (w *Disk) loadWalletTools(df diskFile) {
	w.familyMembers = append([]FamilyMember(nil), df.FamilyMembers...)
	w.familyNext = df.FamilyNext
	var maxIdx uint32
	seen := false
	for _, m := range w.familyMembers {
		if !seen || m.Index >= maxIdx {
			maxIdx = m.Index
			seen = true
		}
		if m.Path == "" {
			// filled below after the loop index is known; path is recomputed per member
		}
	}
	for i := range w.familyMembers {
		if w.familyMembers[i].Path == "" {
			w.familyMembers[i].Path = familyPathText(w.familyMembers[i].Index)
		}
	}
	if seen && w.familyNext <= maxIdx {
		w.familyNext = maxIdx + 1
	}
	w.checkNext = df.CheckNext
	w.multisigNext = df.MultisigNext
	w.bankChecks = nil
	if !df.Encrypted {
		w.checkKeyHex = nil
	}
	for _, row := range df.BankChecks {
		if strings.TrimSpace(row.ID) == "" || strings.TrimSpace(row.Address) == "" {
			continue
		}
		w.bankChecks = append(w.bankChecks, BankCheck{
			ID: row.ID, PayTo: row.PayTo, Amount: row.Amount, UnlockUnix: row.UnlockUnix,
			ExpireUnix: row.ExpireUnix, Memo: row.Memo, Address: row.Address, RedeemHex: row.RedeemHex,
			HDIndex: row.HDIndex, HDPath: row.HDPath,
			TxID: row.TxID, Status: row.Status, Created: row.Created,
		})
		if row.HDPath != "" && row.HDIndex+1 > w.checkNext {
			w.checkNext = row.HDIndex + 1
		}
		if !df.Encrypted && strings.TrimSpace(row.CashoutKeyHex) != "" {
			if w.checkKeyHex == nil {
				w.checkKeyHex = make(map[string]string)
			}
			w.checkKeyHex[row.ID] = strings.TrimSpace(row.CashoutKeyHex)
		}
	}
	w.multisigs = append([]MultisigWallet(nil), df.Multisigs...)
	for _, m := range w.multisigs {
		if m.OurKeyIndex != nil && *m.OurKeyIndex+1 > w.multisigNext {
			w.multisigNext = *m.OurKeyIndex + 1
		}
	}
}

func (w *Disk) writeWalletToolsLocked(df *diskFile) {
	if len(w.familyMembers) > 0 {
		df.FamilyMembers = append([]FamilyMember(nil), w.familyMembers...)
	}
	df.FamilyNext = w.familyNext
	df.CheckNext = w.checkNext
	df.MultisigNext = w.multisigNext
	if len(w.bankChecks) > 0 {
		df.BankChecks = make([]bankCheckDisk, len(w.bankChecks))
		for i, c := range w.bankChecks {
			row := bankCheckDisk{
				ID: c.ID, PayTo: c.PayTo, Amount: c.Amount, UnlockUnix: c.UnlockUnix,
				ExpireUnix: c.ExpireUnix, Memo: c.Memo, Address: c.Address, RedeemHex: c.RedeemHex,
				HDIndex: c.HDIndex, HDPath: c.HDPath,
				TxID: c.TxID, Status: c.Status, Created: c.Created,
			}
			if !w.encrypted {
				row.CashoutKeyHex = w.checkKeyHex[c.ID]
			}
			df.BankChecks[i] = row
		}
	}
	if len(w.multisigs) > 0 {
		df.Multisigs = append([]MultisigWallet(nil), w.multisigs...)
	}
}

func (w *Disk) CreateFamilyMember(name string) (FamilyMember, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return FamilyMember{}, fmt.Errorf("enter a name")
	}
	if utf8.RuneCountInString(name) > 64 {
		return FamilyMember{}, fmt.Errorf("name is too long")
	}
	if err := w.requireUnlocked(); err != nil {
		return FamilyMember{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		return FamilyMember{}, fmt.Errorf("this wallet has no HD seed")
	}
	idx := w.familyNext
	d, err := w.deriveHD(w.hdSeed, bip44FamilyPath(0, idx))
	if err != nil {
		return FamilyMember{}, err
	}
	m := FamilyMember{
		ID: newToolID(), Name: name, Index: idx, Address: d.Addr,
		Path: familyPathText(idx), Created: time.Now().Unix(),
	}
	w.familyMembers = append(w.familyMembers, m)
	w.familyNext = idx + 1
	return m, w.saveLocked()
}

func (w *Disk) ListFamilyMembers() []FamilyMember {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := append([]FamilyMember(nil), w.familyMembers...)
	if out == nil {
		out = []FamilyMember{}
	}
	return out
}

func (w *Disk) RemoveFamilyMember(id string) error {
	id = strings.TrimSpace(id)
	w.mu.Lock()
	defer w.mu.Unlock()
	next := w.familyMembers[:0]
	found := false
	var kept FamilyMember
	for _, m := range w.familyMembers {
		if m.ID == id {
			found = true
			kept = m
			continue
		}
		next = append(next, m)
	}
	if !found {
		return fmt.Errorf("family member not found")
	}
	w.retainFamilyAddressLocked(kept)
	w.familyMembers = next
	return w.saveLocked()
}

// FamilyActivationKey derives the xprv DogecoinWallet.org expects. It is not written to disk.
func (w *Disk) FamilyActivationKey(id string, mainnet bool) (FamilyActivation, error) {
	id = strings.TrimSpace(id)
	if err := w.requireUnlocked(); err != nil {
		return FamilyActivation{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		return FamilyActivation{}, fmt.Errorf("this wallet has no HD seed")
	}
	var m FamilyMember
	found := false
	for _, row := range w.familyMembers {
		if row.ID == id {
			m = row
			found = true
			break
		}
	}
	if !found {
		return FamilyActivation{}, fmt.Errorf("family member not found")
	}
	xprv, err := exportFamilyXprvMode(w.hdSeed, m.Index, mainnet, w.hdLegacyBIP32)
	if err != nil {
		return FamilyActivation{}, err
	}
	if xprv == "" {
		return FamilyActivation{}, fmt.Errorf("could not build the family key")
	}
	return FamilyActivation{ID: m.ID, Name: m.Name, Address: m.Address, Path: familyPathText(m.Index), Xprv: xprv}, nil
}

// familyP2PKH rebuilds the member's script from the address. It does not need the seed.
func familyP2PKH(addr string) []byte {
	_, h160, err := chain.Base58CheckDecode(strings.TrimSpace(addr))
	if err != nil {
		return nil
	}
	return chain.P2PKHScriptFromPubKeyHash(h160)
}

// SetFamilySpendUnlocked lets the parent spend this member's coins, or locks them again.
func (w *Disk) SetFamilySpendUnlocked(id string, unlocked bool) (FamilyMember, error) {
	id = strings.TrimSpace(id)
	if unlocked {
		if err := w.requireUnlocked(); err != nil {
			return FamilyMember{}, err
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.familyMembers {
		if w.familyMembers[i].ID != id {
			continue
		}
		w.familyMembers[i].SpendUnlocked = unlocked
		if err := w.saveLocked(); err != nil {
			return FamilyMember{}, err
		}
		return w.familyMembers[i], nil
	}
	return FamilyMember{}, fmt.Errorf("family member not found")
}

// FamilySpendLockedAddresses are child addresses the parent must not spend.
func (w *Disk) FamilySpendLockedAddresses() []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, m := range w.familyMembers {
		if m.SpendUnlocked || strings.TrimSpace(m.Address) == "" {
			continue
		}
		out = append(out, m.Address)
	}
	return out
}

// OwnedBalanceForAddress sums wallet-owned unspent coins paying addr.
func (w *Disk) OwnedBalanceForAddress(addr string) (koinu int64, n int) {
	if w == nil {
		return 0, 0
	}
	addr = strings.TrimSpace(addr)
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.ownedCoins {
		if c.Address == addr {
			koinu += c.Value
			n++
		}
	}
	return koinu, n
}

// OwnedOutpointsForAddress lists wallet-owned coins paying addr.
func (w *Disk) OwnedOutpointsForAddress(addr string) []LockedOutpoint {
	if w == nil {
		return nil
	}
	addr = strings.TrimSpace(addr)
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []LockedOutpoint
	for _, c := range w.ownedCoins {
		if c.Address != addr || c.TxID == "" {
			continue
		}
		out = append(out, LockedOutpoint{TxID: c.TxID, Vout: c.Vout})
	}
	return out
}

func (w *Disk) CreateBankCheck(scriptHashVer, wifVer byte, in CheckDraft) (BankCheck, error) {
	in.PayTo = strings.TrimSpace(in.PayTo)
	in.Memo = strings.TrimSpace(in.Memo)
	if in.PayTo == "" {
		return BankCheck{}, fmt.Errorf("enter who the check is payable to")
	}
	if utf8.RuneCountInString(in.PayTo) > 64 || utf8.RuneCountInString(in.Memo) > 140 {
		return BankCheck{}, fmt.Errorf("name or memo is too long")
	}
	if in.Amount < 0 {
		return BankCheck{}, fmt.Errorf("amount must be zero or more")
	}
	if in.UnlockUnix < 500_000_000 {
		return BankCheck{}, fmt.Errorf("pick an unlock date")
	}
	if in.ExpireUnix > 0 && in.ExpireUnix <= in.UnlockUnix {
		return BankCheck{}, fmt.Errorf("expiry must be after the unlock date")
	}
	if err := w.requireUnlocked(); err != nil {
		return BankCheck{}, err
	}
	payee, hdIndex, hdPath, err := w.allocateCheckKey()
	if err != nil {
		return BankCheck{}, err
	}
	pub := payee.PubKey().SerializeCompressed()
	ph := chain.Hash160(pub)
	if len(ph) != 20 {
		return BankCheck{}, fmt.Errorf("payee hash failed")
	}
	var payeeHash [20]byte
	copy(payeeHash[:], ph)
	var ownerHash [20]byte
	if in.ExpireUnix > 0 {
		w.mu.Lock()
		ownerAddr := w.addr
		w.mu.Unlock()
		_, h160, err := chain.Base58CheckDecode(ownerAddr)
		if err != nil {
			return BankCheck{}, fmt.Errorf("wallet address: %w", err)
		}
		ownerHash = h160
	}
	redeem, err := buildCheckRedeem(in.UnlockUnix, payeeHash, in.ExpireUnix, ownerHash)
	if err != nil {
		return BankCheck{}, err
	}
	sum := chain.Hash160(redeem)
	if len(sum) != 20 {
		return BankCheck{}, fmt.Errorf("check address failed")
	}
	var sh [20]byte
	copy(sh[:], sum)
	pk := chain.P2SHScriptFromScriptHash(sh)
	addr := chain.PayToScriptHashAddress(pk, scriptHashVer)
	if addr == "" {
		return BankCheck{}, fmt.Errorf("check address failed")
	}
	if err := w.AddWatchScript(pk); err != nil {
		return BankCheck{}, err
	}
	if err := w.SetWatchRedeem(pk, redeem); err != nil {
		return BankCheck{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	id := newToolID()
	if w.checkKeyHex == nil {
		w.checkKeyHex = make(map[string]string)
	}
	w.checkKeyHex[id] = hex.EncodeToString(payee.Serialize())
	rec := BankCheck{
		ID: id, PayTo: in.PayTo, Amount: in.Amount, UnlockUnix: in.UnlockUnix,
		ExpireUnix: in.ExpireUnix, Memo: in.Memo, Address: addr,
		RedeemHex: hex.EncodeToString(redeem), HDIndex: hdIndex, HDPath: hdPath,
		Status: "open", Created: time.Now().Unix(),
	}
	w.bankChecks = append(w.bankChecks, rec)
	if err := w.saveLocked(); err != nil {
		return BankCheck{}, err
	}
	return w.presentCheckLocked(rec, wifVer), nil
}

func (w *Disk) allocateCheckKey() (payee *secp256k1.PrivateKey, index uint32, path string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hdEnabled() {
		payee, err = secp256k1.NewPrivateKey()
		return payee, 0, "", err
	}
	index = w.checkNext
	d, err := w.deriveCheck(index)
	if err != nil {
		return nil, 0, "", err
	}
	w.checkNext = index + 1
	return d.Priv, index, checkPathText(index), nil
}

func (w *Disk) fillDerivedCheckKeysLocked() {
	if !w.hdEnabled() || w.priv == nil {
		return
	}
	for _, c := range w.bankChecks {
		if c.HDPath == "" {
			continue
		}
		if w.checkKeyHex != nil && strings.TrimSpace(w.checkKeyHex[c.ID]) != "" {
			continue
		}
		d, err := w.deriveCheck(c.HDIndex)
		if err != nil || d.Priv == nil {
			continue
		}
		if w.checkKeyHex == nil {
			w.checkKeyHex = make(map[string]string)
		}
		w.checkKeyHex[c.ID] = hex.EncodeToString(d.Priv.Serialize())
	}
}

func (w *Disk) ListBankChecks(wifVer byte) []BankCheck {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fillDerivedCheckKeysLocked()
	out := make([]BankCheck, 0, len(w.bankChecks))
	for _, c := range w.bankChecks {
		out = append(out, w.presentCheckLocked(c, wifVer))
	}
	return out
}

func (w *Disk) presentCheckLocked(c BankCheck, wifVer byte) BankCheck {
	hx := ""
	if w.checkKeyHex != nil {
		hx = w.checkKeyHex[c.ID]
	}
	if hx != "" {
		raw, err := hex.DecodeString(hx)
		if err == nil && len(raw) == 32 {
			if wif, err := chain.EncodeWIF(raw, wifVer, true); err == nil {
				c.CashoutWIF = wif
			}
		}
	} else if w.encrypted && !w.isUnlockedLocked() {
		c.CashoutLocked = true
	}
	if c.Status == "" {
		c.Status = "open"
	}
	return c
}

func (w *Disk) MarkCheckFunded(id, txid string) error {
	id = strings.TrimSpace(id)
	txid = strings.TrimSpace(strings.ToLower(txid))
	if len(txid) != 64 {
		return fmt.Errorf("missing transaction id")
	}
	for _, c := range txid {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("missing transaction id")
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.bankChecks {
		if w.bankChecks[i].ID != id {
			continue
		}
		w.bankChecks[i].TxID = txid
		w.bankChecks[i].Status = "funded"
		return w.saveLocked()
	}
	return fmt.Errorf("check not found")
}

func (w *Disk) RemoveBankCheck(id string) error {
	id = strings.TrimSpace(id)
	w.mu.Lock()
	defer w.mu.Unlock()
	next := w.bankChecks[:0]
	found := false
	for _, c := range w.bankChecks {
		if c.ID == id {
			found = true
			continue
		}
		next = append(next, c)
	}
	if !found {
		return fmt.Errorf("check not found")
	}
	w.bankChecks = next
	delete(w.checkKeyHex, id)
	return w.saveLocked()
}

func (w *Disk) SaveMultisig(label string, nRequired int, address, redeemHex string, pubs []string) (MultisigWallet, error) {
	if err := w.requireUnlocked(); err != nil {
		return MultisigWallet{}, err
	}
	label = strings.TrimSpace(label)
	address = strings.TrimSpace(address)
	redeemHex = strings.TrimSpace(strings.ToLower(redeemHex))
	if label == "" {
		label = "Multisig"
	}
	if utf8.RuneCountInString(label) > 64 {
		return MultisigWallet{}, fmt.Errorf("name is too long")
	}
	if address == "" || redeemHex == "" || nRequired < 1 || len(pubs) < nRequired {
		return MultisigWallet{}, fmt.Errorf("multisig is incomplete")
	}
	redeem, err := hex.DecodeString(redeemHex)
	if err != nil || len(redeem) == 0 {
		return MultisigWallet{}, fmt.Errorf("bad redeem script")
	}
	sum := chain.Hash160(redeem)
	if len(sum) != 20 {
		return MultisigWallet{}, fmt.Errorf("bad redeem script")
	}
	var sh [20]byte
	copy(sh[:], sum)
	pk := chain.P2SHScriptFromScriptHash(sh)
	if err := w.AddWatchScript(pk); err != nil {
		return MultisigWallet{}, err
	}
	if err := w.SetWatchRedeem(pk, redeem); err != nil {
		return MultisigWallet{}, err
	}
	clean := make([]string, 0, len(pubs))
	for _, p := range pubs {
		p = strings.TrimSpace(strings.ToLower(strings.TrimPrefix(p, "0x")))
		if p != "" {
			clean = append(clean, p)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	row := MultisigWallet{
		ID: newToolID(), Label: label, NRequired: nRequired, M: len(clean),
		Address: address, RedeemHex: redeemHex, PubKeys: clean, Created: time.Now().Unix(),
	}
	w.noteOurMultisigKeyLocked(&row)
	w.multisigs = append(w.multisigs, row)
	return row, w.saveLocked()
}

func (w *Disk) noteOurMultisigKeyLocked(m *MultisigWallet) {
	if m == nil || !w.hdEnabled() || w.multisigNext == 0 {
		return
	}
	for i := uint32(0); i < w.multisigNext; i++ {
		d, err := w.deriveMultisig(i)
		if err != nil || d.Priv == nil {
			continue
		}
		pub := hex.EncodeToString(d.Priv.PubKey().SerializeCompressed())
		for _, p := range m.PubKeys {
			if strings.EqualFold(strings.TrimSpace(p), pub) {
				idx := i
				m.OurKeyIndex = &idx
				m.OurKeyPath = multisigPathText(i)
				return
			}
		}
	}
}

func (w *Disk) ListMultisigs() []MultisigWallet {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := append([]MultisigWallet(nil), w.multisigs...)
	if out == nil {
		out = []MultisigWallet{}
	}
	return out
}

func (w *Disk) RemoveMultisig(id string) error {
	id = strings.TrimSpace(id)
	w.mu.Lock()
	defer w.mu.Unlock()
	next := w.multisigs[:0]
	found := false
	for _, m := range w.multisigs {
		if m.ID == id {
			found = true
			continue
		}
		next = append(next, m)
	}
	if !found {
		return fmt.Errorf("multisig not found")
	}
	w.multisigs = next
	return w.saveLocked()
}

// NewCosignerPubKey derives a multisig cosigner on m/44'/3'/0'/5. It does not use a receive address.
func (w *Disk) NewCosignerPubKey() (addr, pubHex, path string, err error) {
	if err := w.requireUnlocked(); err != nil {
		return "", "", "", err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.priv == nil {
		return "", "", "", fmt.Errorf("no key")
	}
	if !w.hdEnabled() {
		pub := w.priv.PubKey().SerializeCompressed()
		return w.addr, hex.EncodeToString(pub), "", nil
	}
	idx := w.multisigNext
	d, err := w.deriveMultisig(idx)
	if err != nil {
		return "", "", "", err
	}
	w.multisigNext = idx + 1
	pub := d.Priv.PubKey().SerializeCompressed()
	path = multisigPathText(idx)
	if err := w.saveLocked(); err != nil {
		return "", "", "", err
	}
	return d.Addr, hex.EncodeToString(pub), path, nil
}

func buildCheckRedeem(unlock int64, payee [20]byte, expire int64, owner [20]byte) ([]byte, error) {
	payeeScript := consensus.BuildCLTVP2PKHRedeemScript(unlock, payee)
	if expire <= 0 {
		return payeeScript, nil
	}
	ownerScript := consensus.BuildCLTVP2PKHRedeemScript(expire, owner)
	out := make([]byte, 0, len(payeeScript)+len(ownerScript)+3)
	out = append(out, 0x63) // OP_IF
	out = append(out, payeeScript...)
	out = append(out, 0x67) // OP_ELSE
	out = append(out, ownerScript...)
	out = append(out, 0x68) // OP_ENDIF
	if len(out) > 520 {
		return nil, fmt.Errorf("check script is too large")
	}
	return out, nil
}

func newToolID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
