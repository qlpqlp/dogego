// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"fmt"
	"os"
)

// ReplaceWithBackup writes a wallet backup over this wallet and loads it into memory
// before any later save can put the previous wallet back. The caller keeps a safety
// copy of the previous file. twofaRaw, when set, becomes the authenticator sidecar.
func (w *Disk) ReplaceWithBackup(data []byte) error {
	if w == nil || w.path == "" {
		return fmt.Errorf("wallet path unknown")
	}
	walletJSON, twofaJSON, err := SplitWalletBackup(data)
	if err != nil {
		return err
	}
	if err := ValidateWalletBackupJSON(walletJSON); err != nil {
		return err
	}
	w.mu.Lock()
	tmp := w.path + ".restore-tmp"
	if err := os.WriteFile(tmp, walletJSON, 0o600); err != nil {
		w.mu.Unlock()
		return err
	}
	if err := os.Rename(tmp, w.path); err != nil {
		_ = os.Remove(tmp)
		w.mu.Unlock()
		return err
	}
	fresh := &Disk{path: w.path, addrVer: w.addrVer, pkhVer: w.pkhVer, shVer: w.shVer}
	if err := fresh.loadFromBytes(walletJSON); err != nil {
		w.mu.Unlock()
		return err
	}
	if len(twofaJSON) > 0 {
		if err := installBackupTwoFA(w.path, twofaJSON, true); err != nil {
			w.mu.Unlock()
			return err
		}
	}
	w.adoptPersistedLocked(fresh)
	w.twofaGuard = nil
	pkh, sh := w.pkhVer, w.shVer
	w.mu.Unlock()
	if pkh != 0 || sh != 0 {
		w.RebuildUsedRecvScripts(pkh, sh)
	}
	return w.ensureKeypoolAfterLoad()
}

// adoptPersistedLocked copies spend state from a wallet loaded from disk.
// Runtime handles (wallet.db, chainstate, filters, the mutex) stay on the live wallet.
func (w *Disk) adoptPersistedLocked(src *Disk) {
	if w == nil || src == nil {
		return
	}
	w.priv = src.priv
	w.addr = src.addr
	w.hdSeed = src.hdSeed
	w.hdPubCache = src.hdPubCache
	w.hdLegacyBIP32 = src.hdLegacyBIP32
	w.hdBIP32Decided = src.hdBIP32Decided
	w.hdExternalNext = src.hdExternalNext
	w.hdDefaultReceiveUsed = src.hdDefaultReceiveUsed
	w.hdChangeNext = src.hdChangeNext
	w.hdKeypool = src.hdKeypool
	w.hdKeypoolCoreIdx = src.hdKeypoolCoreIdx
	w.hdChangeKeypool = src.hdChangeKeypool
	w.hdNodeTipEnabled = src.hdNodeTipEnabled
	w.hdPubScripts = src.hdPubScripts
	w.hdScriptsScanned = src.hdScriptsScanned
	w.historyScanVerified = src.historyScanVerified
	w.historyRescanSet = src.historyRescanSet
	w.historyRescanFrom = src.historyRescanFrom
	w.watchScripts = src.watchScripts
	w.watchRedeems = src.watchRedeems
	w.payTxFee = src.payTxFee
	w.locked = src.locked
	w.labels = src.labels
	w.sendContacts = src.sendContacts
	w.familyMembers = src.familyMembers
	w.familyNext = src.familyNext
	w.retained = src.retained
	w.importedHD = src.importedHD
	w.hdRevokedReceive = src.hdRevokedReceive
	w.hdRevokedChange = src.hdRevokedChange
	w.hdRevokedFamily = src.hdRevokedFamily
	w.hdNodeTipRevoked = src.hdNodeTipRevoked
	w.bankChecks = src.bankChecks
	w.checkNext = src.checkNext
	w.checkKeyHex = src.checkKeyHex
	w.multisigs = src.multisigs
	w.multisigNext = src.multisigNext
	w.replacements = src.replacements
	w.abandoned = src.abandoned
	w.prunedImports = src.prunedImports
	w.extraPrivHex = src.extraPrivHex
	w.encrypted = src.encrypted
	w.encSalt = src.encSalt
	w.encNonce = src.encNonce
	w.encCipher = src.encCipher
	w.sessionKey = src.sessionKey
	w.unlockUntil = src.unlockUntil
	w.scannedTx = src.scannedTx
	w.ownedCoins = src.ownedCoins
	w.ownedUndo = src.ownedUndo
	w.ownedSeeded = src.ownedSeeded
	w.avoidReuse = src.avoidReuse
	w.pqCommitmentsEnabled = src.pqCommitmentsEnabled
	w.pqCarrierEnabled = src.pqCarrierEnabled
	w.pqCommitSeed = src.pqCommitSeed
	w.pqTag = src.pqTag
	w.pqSendCounter = src.pqSendCounter
	w.pqKeys = src.pqKeys
	w.pqDiskMigration = src.pqDiskMigration
	w.usedRecvScripts = src.usedRecvScripts
	w.importedDesc = src.importedDesc
	w.rotatePending = nil
	w.keyImportBatch = 0
	w.keyImportDirty = false
	w.importHold = 0
	w.importedPubScripts = src.importedPubScripts
}
