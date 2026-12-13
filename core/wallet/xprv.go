// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package wallet

import (
	"crypto/sha256"
	"encoding/binary"

	"dogego/chain"
	"golang.org/x/crypto/ripemd160"
)

// Dogecoin Core EXT_SECRET_KEY (chainparams.cpp). DogecoinWallet.org scans this xprv to turn on a family member.
const (
	dogeMainnetBIP32PrivVersion uint32 = 0x02fac398 // dgpv
	dogeTestnetBIP32PrivVersion uint32 = 0x04358394 // tprv
)

// bip44FamilyPath is m/44'/3'/account'/3/index.
// Change index 3 stays clear of receive (0), change (1), and the node-tip key (2).
func bip44FamilyPath(account, index uint32) []uint32 {
	return []uint32{
		hardenedFlag + bip44Purpose,
		hardenedFlag + bip44CoinType,
		hardenedFlag + account,
		3,
		index,
	}
}

func familyPathText(index uint32) string {
	return "m/44'/3'/0'/3/" + u32dec(index)
}

// bip44CheckPath is m/44'/3'/account'/4/index.
// Change index 4 is only for written checks. It is not receive, change, node tip, or family.
func bip44CheckPath(account, index uint32) []uint32 {
	return []uint32{
		hardenedFlag + bip44Purpose,
		hardenedFlag + bip44CoinType,
		hardenedFlag + account,
		4,
		index,
	}
}

func checkPathText(index uint32) string {
	return "m/44'/3'/0'/4/" + u32dec(index)
}

// bip44MultisigPath is m/44'/3'/account'/5/index.
// Change index 5 is only for this wallet's multisig cosigner keys.
func bip44MultisigPath(account, index uint32) []uint32 {
	return []uint32{
		hardenedFlag + bip44Purpose,
		hardenedFlag + bip44CoinType,
		hardenedFlag + account,
		5,
		index,
	}
}

func multisigPathText(index uint32) string {
	return "m/44'/3'/0'/5/" + u32dec(index)
}

func u32dec(n uint32) string {
	if n == 0 {
		return "0"
	}
	var b [10]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func exportFamilyXprv(seed []byte, index uint32, mainnet bool) (string, error) {
	return exportFamilyXprvMode(seed, index, mainnet, false)
}

func exportFamilyXprvMode(seed []byte, index uint32, mainnet, legacyNonHardened bool) (string, error) {
	ver := dogeTestnetBIP32PrivVersion
	if mainnet {
		ver = dogeMainnetBIP32PrivVersion
	}
	return exportXprvMode(seed, bip44FamilyPath(0, index), ver, legacyNonHardened)
}

func exportXprv(seed []byte, path []uint32, version uint32) (string, error) {
	return exportXprvMode(seed, path, version, false)
}

func exportXprvMode(seed []byte, path []uint32, version uint32, legacyNonHardened bool) (string, error) {
	k, err := masterKeyFromSeed(seed)
	if err != nil {
		return "", err
	}
	var parentFP uint32
	var child uint32
	depth := byte(0)
	for _, idx := range path {
		parentFP = bip32Fingerprint(k)
		next, err := k.childMode(idx, legacyNonHardened)
		if err != nil {
			return "", err
		}
		k = next
		depth++
		child = idx
	}
	return serializeXprv(k, depth, parentFP, child, version), nil
}

func bip32Fingerprint(k *extendedKey) uint32 {
	pub := k.key.PubKey().SerializeCompressed()
	h := sha256.Sum256(pub)
	r := ripemd160.New()
	_, _ = r.Write(h[:])
	sum := r.Sum(nil)
	return binary.BigEndian.Uint32(sum[:4])
}

func serializeXprv(k *extendedKey, depth byte, parentFP, child, version uint32) string {
	buf := make([]byte, 78)
	binary.BigEndian.PutUint32(buf[0:4], version)
	buf[4] = depth
	binary.BigEndian.PutUint32(buf[5:9], parentFP)
	binary.BigEndian.PutUint32(buf[9:13], child)
	copy(buf[13:45], k.chainCode[:])
	buf[45] = 0x00
	secret := k.key.Serialize()
	copy(buf[46:78], secret)
	return chain.Base58CheckEncodeBytes(buf)
}
