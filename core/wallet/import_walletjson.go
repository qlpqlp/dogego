// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dogego/chain"
)

// walletJSONImportCap is how many HD indexes are derived from an imported
// wallet.json when its public script list is shorter than the counters.
const walletJSONImportCap = 2000

// WalletJSONProbe is the public preview of a DogeGo wallet.json. No secrets.
type WalletJSONProbe struct {
	Encrypted       bool   `json:"encrypted"`
	Address         string `json:"address,omitempty"`
	Format          string `json:"format,omitempty"`
	PubScriptCount  int    `json:"pub_script_count"`
	NeedsPassphrase bool   `json:"needs_passphrase"`
	IsCurrentWallet bool   `json:"is_current_wallet,omitempty"`
}

// WalletJSONMerge is how many spend keys and public scripts were added.
type WalletJSONMerge struct {
	Keys             int
	Scripts          int
	Encrypted        bool
	Address          string
	ScriptsTruncated bool
}

// ProbeWalletJSON reads a DogeGo wallet.json far enough to show the address
// and whether a passphrase is required. It does not decrypt secrets.
func ProbeWalletJSON(path string) (WalletJSONProbe, error) {
	df, err := readWalletJSONFile(path)
	if err != nil {
		return WalletJSONProbe{}, err
	}
	return WalletJSONProbe{
		Encrypted:       df.Encrypted,
		Address:         strings.TrimSpace(df.Address),
		Format:          df.WalletFormat,
		PubScriptCount:  len(df.HDPubScripts),
		NeedsPassphrase: df.Encrypted,
	}, nil
}

// MergeWalletJSON adds spend keys from another DogeGo wallet.json next to the
// keys already in dst. The file on dst is not replaced. An encrypted source
// file needs that file's passphrase. dst must already be unlocked.
func MergeWalletJSON(dst *Disk, path, filePassphrase string, wifVer byte) (WalletJSONMerge, error) {
	if dst == nil {
		return WalletJSONMerge{}, fmt.Errorf("no wallet")
	}
	if SameWalletFile(dst.FilePath(), path) {
		return WalletJSONMerge{}, fmt.Errorf("that wallet.json is the one this node is already using")
	}
	df, err := readWalletJSONFile(path)
	if err != nil {
		return WalletJSONMerge{}, err
	}
	sec, err := walletSecretsFromFile(df, filePassphrase)
	if err != nil {
		return WalletJSONMerge{}, err
	}
	out := WalletJSONMerge{
		Encrypted: df.Encrypted,
		Address:   strings.TrimSpace(df.Address),
	}
	dst.BeginKeyImport()
	defer func() { _ = dst.EndKeyImport() }()

	addHex := func(hx string) error {
		hx = strings.TrimSpace(hx)
		if hx == "" {
			return nil
		}
		wif, err := hexPrivToWIF(hx, wifVer)
		if err != nil {
			return err
		}
		if err := dst.ImportPrivKey(wif, wifVer, dst.addrVer); err != nil {
			return err
		}
		out.Keys++
		return nil
	}
	if err := addHex(sec.PrivKeyHex); err != nil {
		return out, err
	}
	for _, hx := range sec.ExtraPrivkeysHex {
		if err := addHex(hx); err != nil {
			return out, err
		}
	}
	if seed, ok := decodeSeed(sec.HDSeedHex); ok {
		addr, err := dst.importHDSeed(seed, df.HDExternalNext, df.HDChangeNext)
		if err != nil {
			return out, err
		}
		if addr != "" && out.Address == "" {
			out.Address = addr
		}
		out.Keys++
	}
	for _, row := range sec.ImportedHD {
		seed, ok := decodeSeed(row.SeedHex)
		if !ok {
			continue
		}
		if _, err := dst.importHDSeed(seed, walletJSONImportCap, walletJSONImportCap); err != nil {
			return out, err
		}
		out.Keys++
	}
	n, truncated := dst.addPublicScriptHex(df.HDPubScripts)
	out.Scripts += n
	out.ScriptsTruncated = truncated
	added, err := dst.importBackupMetadata(sec, df, wifVer)
	if err != nil {
		return out, err
	}
	out.Keys += added
	if err := dst.EndKeyImport(); err != nil {
		return out, err
	}
	return out, nil
}

func (w *Disk) importHDSeed(seed []byte, recvN, chgN uint32) (string, error) {
	if err := w.requireUnlocked(); err != nil {
		return "", err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	addr, err := w.addMnemonicLocked(seed)
	if err != nil {
		return "", err
	}
	var acc *importedHDAccount
	for i := range w.importedHD {
		if !w.importedHD[i].isCore() && bytes.Equal(w.importedHD[i].Seed, seed) {
			acc = &w.importedHD[i]
			break
		}
	}
	if acc == nil && w.hdEnabled() && bytes.Equal(w.hdSeed, seed) {
		w.refreshHDPubScriptsLocked()
		return addr, nil
	}
	if acc != nil {
		w.extendImportedAccountLocked(acc, seed, recvN, chgN)
	}
	return addr, nil
}

func (w *Disk) extendImportedAccountLocked(acc *importedHDAccount, seed []byte, recvN, chgN uint32) {
	if recvN > walletJSONImportCap {
		recvN = walletJSONImportCap
	}
	if chgN > walletJSONImportCap {
		chgN = walletJSONImportCap
	}
	for uint32(len(acc.Receive)) < recvN {
		i := uint32(len(acc.Receive))
		d, err := deriveHDAt(seed, w.addrVer, bip44ReceivePath(0, i))
		if err != nil {
			break
		}
		acc.Receive = append(acc.Receive, d.Addr)
		w.rememberImportedScriptBytesLocked(d.Script)
	}
	for uint32(len(acc.Change)) < chgN {
		i := uint32(len(acc.Change))
		d, err := deriveHDAt(seed, w.addrVer, bip44ChangePath(0, i))
		if err != nil {
			break
		}
		acc.Change = append(acc.Change, d.Addr)
		w.rememberImportedScriptBytesLocked(d.Script)
	}
}

func (w *Disk) addPublicScriptHex(rows []string) (int, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	before := len(w.importedPubScripts)
	truncated := false
	for i, h := range rows {
		if i >= walletJSONImportCap {
			truncated = true
			break
		}
		h = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(h), "0x"))
		b, err := hex.DecodeString(h)
		if err != nil || len(b) == 0 {
			continue
		}
		w.rememberImportedScriptBytesLocked(b)
	}
	return len(w.importedPubScripts) - before, truncated
}

func readWalletJSONFile(path string) (diskFile, error) {
	var df diskFile
	b, err := os.ReadFile(path)
	if err != nil {
		return df, fmt.Errorf("cannot open wallet.json")
	}
	if err := json.Unmarshal(b, &df); err != nil {
		return df, fmt.Errorf("that file is not a DogeGo wallet.json")
	}
	if !df.Encrypted && strings.TrimSpace(df.PrivKeyHex) == "" && strings.TrimSpace(df.HDSeedHex) == "" && len(df.HDPubScripts) == 0 {
		return df, fmt.Errorf("that file is not a DogeGo wallet.json")
	}
	return df, nil
}

func walletSecretsFromFile(df diskFile, passphrase string) (walletSecrets, error) {
	if !df.Encrypted {
		sec := walletSecrets{
			PrivKeyHex:       df.PrivKeyHex,
			HDSeedHex:        df.HDSeedHex,
			ExtraPrivkeysHex: append([]string(nil), df.ExtraPrivkeysHex...),
		}
		for _, row := range df.ImportedHD {
			if strings.TrimSpace(row.SeedHex) == "" {
				continue
			}
			sec.ImportedHD = append(sec.ImportedHD, importedHDSecret{ID: row.ID, SeedHex: row.SeedHex})
		}
		return sec, nil
	}
	if strings.TrimSpace(passphrase) == "" {
		return walletSecrets{}, fmt.Errorf("that wallet.json is encrypted. Enter its passphrase")
	}
	salt, err := hex.DecodeString(stringsTrimHex(df.EncryptSaltHex))
	if err != nil || len(salt) == 0 {
		return walletSecrets{}, fmt.Errorf("wallet.json: bad encrypt_salt_hex")
	}
	nonce, err := hex.DecodeString(stringsTrimHex(df.EncryptNonceHex))
	if err != nil || len(nonce) == 0 {
		return walletSecrets{}, fmt.Errorf("wallet.json: bad encrypt_nonce_hex")
	}
	ciphertext, err := hex.DecodeString(stringsTrimHex(df.SecretsCipherHex))
	if err != nil || len(ciphertext) == 0 {
		return walletSecrets{}, fmt.Errorf("wallet.json: bad secrets_cipher_hex")
	}
	key, err := deriveKey(passphrase, salt)
	if err != nil {
		return walletSecrets{}, err
	}
	sec, err := openSecrets(key, nonce, ciphertext)
	if err != nil {
		return walletSecrets{}, fmt.Errorf("wallet.json passphrase was not accepted")
	}
	return sec, nil
}

// importBackupMetadata pulls family, check, and multisig keys off the source seed
// and stores them as extra keys on dst. Those paths are not the destination's
// own family or multisig indexes. Watch scripts, labels, and the send address
// book are copied with them.
func (w *Disk) importBackupMetadata(sec walletSecrets, df diskFile, wifVer byte) (int, error) {
	n := 0
	seed, hasSeed := decodeSeed(sec.HDSeedHex)
	importKey := func(hx string) error {
		hx = strings.TrimSpace(hx)
		if hx == "" {
			return nil
		}
		if err := w.importHexKey(hx, wifVer); err != nil {
			return err
		}
		n++
		return nil
	}
	if hasSeed {
		revoked := make(map[uint32]struct{}, len(df.HDRevokedFamily))
		for _, idx := range df.HDRevokedFamily {
			revoked[idx] = struct{}{}
		}
		for _, m := range df.FamilyMembers {
			if _, skip := revoked[m.Index]; skip {
				continue
			}
			d, err := deriveHDAt(seed, w.addrVer, bip44FamilyPath(0, m.Index))
			if err != nil || d.Priv == nil {
				continue
			}
			if err := importKey(hex.EncodeToString(d.Priv.Serialize())); err != nil {
				return n, err
			}
		}
		for _, m := range df.Multisigs {
			if m.OurKeyIndex == nil {
				continue
			}
			d, err := deriveHDAt(seed, w.addrVer, bip44MultisigPath(0, *m.OurKeyIndex))
			if err != nil || d.Priv == nil {
				continue
			}
			if err := importKey(hex.EncodeToString(d.Priv.Serialize())); err != nil {
				return n, err
			}
		}
	}
	for _, c := range df.BankChecks {
		hx := strings.TrimSpace(c.CashoutKeyHex)
		if hx == "" && sec.CheckKeys != nil {
			hx = sec.CheckKeys[c.ID]
		}
		if hx == "" && hasSeed {
			d, err := deriveHDAt(seed, w.addrVer, bip44CheckPath(0, c.HDIndex))
			if err == nil && d.Priv != nil {
				hx = hex.EncodeToString(d.Priv.Serialize())
			}
		}
		if err := importKey(hx); err != nil {
			return n, err
		}
	}
	for _, h := range df.WatchScripts {
		h = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(h)), "0x")
		b, err := hex.DecodeString(h)
		if err != nil || len(b) == 0 {
			continue
		}
		if err := w.AddWatchScript(b); err != nil {
			return n, err
		}
	}
	for spkHex, redeemHex := range df.WatchRedeems {
		spk, err1 := hex.DecodeString(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(spkHex)), "0x"))
		redeem, err2 := hex.DecodeString(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(redeemHex)), "0x"))
		if err1 != nil || err2 != nil || len(spk) == 0 || len(redeem) == 0 {
			continue
		}
		if err := w.SetWatchRedeem(spk, redeem); err != nil {
			return n, err
		}
	}
	for addr, label := range df.Labels {
		if strings.TrimSpace(addr) == "" || strings.TrimSpace(label) == "" {
			continue
		}
		if err := w.SetLabel(addr, label); err != nil {
			return n, err
		}
	}
	for addr, label := range df.SendContacts {
		if strings.TrimSpace(addr) == "" || strings.TrimSpace(label) == "" {
			continue
		}
		if err := w.SetSendContact(addr, label); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (w *Disk) importHexKey(hx string, wifVer byte) error {
	wif, err := hexPrivToWIF(hx, wifVer)
	if err != nil {
		return err
	}
	return w.ImportPrivKey(wif, wifVer, w.addrVer)
}

func hexPrivToWIF(hx string, wifVer byte) (string, error) {
	hx = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(hx), "0x"))
	raw, err := hex.DecodeString(hx)
	if err != nil || len(raw) != 32 {
		return "", fmt.Errorf("bad private key")
	}
	return chain.EncodeWIF(raw, wifVer, true)
}

func decodeSeed(hx string) ([]byte, bool) {
	hx = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(hx), "0x"))
	if hx == "" {
		return nil, false
	}
	raw, err := hex.DecodeString(hx)
	if err != nil || len(raw) < 16 || len(raw) > 64 {
		return nil, false
	}
	return raw, true
}

// SameWalletFile reports whether two paths name the same wallet.json.
func SameWalletFile(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return strings.EqualFold(aa, bb)
}
