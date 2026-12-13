// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package pqcrypto

import (
	"crypto"
	"crypto/rand"
	"testing"

	"github.com/pornin/go-fn-dsa/fndsa"
)

func TestFalconRoundTrip(t *testing.T) {
	s := Falcon512{}
	if !s.LibdogecoinCompatible() {
		t.Fatal("new FLC1 must use the classic Falcon encoding the explorer verifies")
	}
	seed := DeriveSeed([]byte("test"), "falcon")
	pk, sk, err := s.GenerateKey(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	if len(pk) != 897 || pk[0] != 0x09 {
		t.Fatalf("pk len=%d header=%#x", len(pk), pk[0])
	}
	msg := DeriveSeed([]byte("msg"), "sighash")
	sig, err := s.Sign(sk, msg[:])
	if err != nil {
		t.Fatal(err)
	}
	if sig[0] != 0x39 || len(sig) < 42 || len(sig) > 752 {
		t.Fatalf("sig len=%d header=%#x", len(sig), sig[0])
	}
	if !s.Verify(pk, msg[:], sig) {
		t.Fatal("falcon verify failed")
	}
	if fndsa.Verify(pk, fndsa.DomainContext(""), crypto.Hash(0), msg[:], sig) {
		t.Fatal("new signature must not verify as FN-DSA")
	}
	sig[41] ^= 0xff
	if s.Verify(pk, msg[:], sig) {
		t.Fatal("tampered signature verified")
	}
	c := s.Commit(pk, sig)
	if c != Commit(pk, sig) {
		t.Fatal("commit mismatch")
	}
}

func TestFalconLegacyFNDSAStillVerifies(t *testing.T) {
	s := Falcon512{}
	seed := DeriveSeed([]byte("legacy-fndsa"), "falcon")
	sk, pk, err := fndsa.KeyGen(9, deterministicReader(seed[:]))
	if err != nil {
		t.Fatal(err)
	}
	msg := DeriveSeed([]byte("old-proof"), "sighash")
	sig, err := fndsa.Sign(rand.Reader, sk, fndsa.DomainContext(""), crypto.Hash(0), msg[:])
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != 666 {
		t.Fatalf("FN-DSA sig len=%d", len(sig))
	}
	if !s.Verify(pk, msg[:], sig) {
		t.Fatal("historical FN-DSA proof must still verify")
	}
}

func TestDilithiumRoundTrip(t *testing.T) {
	s := Dilithium2{}
	seed := DeriveSeed([]byte("dil"), "dilithium")
	pk, sk, err := s.GenerateKey(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	msg := DeriveSeed([]byte("m2"), "sighash")
	sig, err := s.Sign(sk, msg[:])
	if err != nil {
		t.Fatal(err)
	}
	if !s.Verify(pk, msg[:], sig) {
		t.Fatal("dilithium verify failed")
	}
}

func TestRaccoonRoundTrip(t *testing.T) {
	s := RaccoonG44{}
	if !s.Available() {
		t.Skip("Raccoon-G-44 requires CGO_ENABLED=1 -tags raccoon_g (libgmp+libmpfr)")
	}
	seed := DeriveSeed([]byte("rcg"), "raccoon")
	pk, sk, err := s.GenerateKey(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	if len(pk) != raccoonPKLen {
		t.Fatalf("pk len=%d want %d", len(pk), raccoonPKLen)
	}
	if len(sk) != raccoonSKLen {
		t.Fatalf("sk len=%d want %d (libdogecoin wire)", len(sk), raccoonSKLen)
	}
	msg := DeriveSeed([]byte("m3"), "sighash")
	sig, err := s.Sign(sk, msg[:])
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != raccoonSigLen {
		t.Fatalf("sig len=%d want %d", len(sig), raccoonSigLen)
	}
	if !s.Verify(pk, msg[:], sig) {
		t.Fatal("raccoon verify failed")
	}
	if !s.LibdogecoinCompatible() {
		t.Fatal("expected libdogecoin-compatible raccoon backend")
	}
	if s.UpstreamRef() == "" {
		t.Fatal("expected upstream ref")
	}
}

func TestRaccoonUnavailableWithoutCGO(t *testing.T) {
	s := RaccoonG44{}
	if s.Available() {
		t.Skip("raccoon backend linked in this build")
	}
	if s.Backend() != "unavailable" {
		t.Fatalf("backend=%q want unavailable", s.Backend())
	}
	seed := DeriveSeed([]byte("x"), "raccoon")
	_, _, err := s.GenerateKey(seed[:])
	if err == nil {
		t.Fatal("expected GenerateKey error without raccoon_g CGO")
	}
}
