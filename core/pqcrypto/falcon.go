// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package pqcrypto

import (
	"crypto"

	"github.com/nullun/go-falcon"
	"github.com/pornin/go-fn-dsa/fndsa"
)

// Falcon512 signs with classic Falcon-512 compressed signatures
// (header 0x39, 40-byte nonce, variable-length s2). That is the encoding
// libdogecoin verifies through liboqs, and the encoding dogechain.com
// checks on PQ Send + PQ Reveal. Older DogeGo proofs used fixed 666-byte
// FN-DSA signatures. Verify still accepts those so historical reveals
// check inside DogeGo. New signatures are never FN-DSA.
type Falcon512 struct{}

func (Falcon512) Name() string        { return "falcon-512" }
func (Falcon512) OPReturnTag() string { return "FLC1" }
func (Falcon512) CarrierTag8() string { return "FLC1FULL" }

// PartTotal is the most carrier parts a new Falcon proof can need.
// A classic compressed signature plus the 897-byte public key usually
// fits in one 1560-byte part. The longest compressed signature needs two.
// The HDR part_total on each reveal is the real count.
func (Falcon512) PartTotal() int              { return 2 }
func (Falcon512) Backend() string             { return "falcon-512-compressed" }
func (Falcon512) LibdogecoinCompatible() bool { return true }

func (Falcon512) GenerateKey(seed []byte) (pk, sk []byte, err error) {
	return falcon.Generate512(seed)
}

func (Falcon512) Sign(sk, message32 []byte) (sig []byte, err error) {
	if len(message32) != 32 {
		return nil, errWant32
	}
	return falcon.Sign512(sk, message32)
}

func (Falcon512) Verify(pk, message32, sig []byte) bool {
	if len(message32) != 32 || len(pk) == 0 || len(sig) == 0 {
		return false
	}
	if falcon.Verify512(pk, sig, message32) {
		return true
	}
	// Historical DogeGo proofs: fixed 666-byte FN-DSA, header 0x39.
	if len(sig) != fndsa.SignatureSize(falconLogN) {
		return false
	}
	return fndsa.Verify(pk, fndsa.DomainContext(""), crypto.Hash(0), message32, sig)
}

func (Falcon512) Commit(pk, sig []byte) [32]byte { return Commit(pk, sig) }

const falconLogN = 9
