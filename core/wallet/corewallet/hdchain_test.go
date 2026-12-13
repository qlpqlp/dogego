// Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
//
// SPDX-License-Identifier: MIT
// See LICENSE for copyright attribution to upstream Bitcoin/Dogecoin Core.

package corewallet

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"testing"

	"dogego/chain"
	"dogego/secp256k1"
	"dogego/wallet/bdb"
)

// testOnlyHDChain encodes a CHDChain value for a test-only fixture wallet.dat.
func testOnlyHDChain(version int32, ext, internal uint32, keyID []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, version)
	_ = binary.Write(&b, binary.LittleEndian, ext)
	b.Write(keyID)
	if version >= 2 {
		_ = binary.Write(&b, binary.LittleEndian, internal)
	}
	return b.Bytes()
}

func TestExtractFindsCoreHDSeed(t *testing.T) {
	p, err := chain.ParamsFor(chain.RebootTestnet)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		version int32
		split   bool
	}{{1, false}, {2, true}} {
		secret := bytes.Repeat([]byte{0x44}, 32) // test-only fixture key
		_, pub := secp256k1.PrivKeyFromBytes(secret)
		pubBytes := pub.SerializeCompressed()
		kv := map[string][]byte{
			encodeWalletDBKey("key", pubBytes):         encodeWalletDBPrivVal(secret),
			string(encodeCompactBlob([]byte("hdchain"))): testOnlyHDChain(tc.version, 7, 3, chain.Hash160(pubBytes)),
		}
		path := filepath.Join(t.TempDir(), "wallet.dat")
		if err := bdb.WriteFixtureWallet(path, kv); err != nil {
			t.Fatal(err)
		}
		ex, err := ExtractDumpLines(path, p.PrivKeyWIFVersion)
		if err != nil {
			t.Fatal(err)
		}
		hd, ok := ex.HDSeed()
		if !ok {
			t.Fatalf("v%d: HD seed not found", tc.version)
		}
		if !bytes.Equal(hd.Seed, secret) || hd.Split != tc.split || hd.ExtIssued != 7 {
			t.Fatalf("v%d: got split=%v ext=%d", tc.version, hd.Split, hd.ExtIssued)
		}
		if tc.split && hd.IntIssued != 3 {
			t.Fatalf("v2 internal counter=%d, want 3", hd.IntIssued)
		}
	}
}

func TestExtractWithoutHDChainHasNoSeed(t *testing.T) {
	p, _ := chain.ParamsFor(chain.RebootTestnet)
	secret := bytes.Repeat([]byte{0x45}, 32) // test-only fixture key
	_, pub := secp256k1.PrivKeyFromBytes(secret)
	path := filepath.Join(t.TempDir(), "wallet.dat")
	if err := WriteTestWalletDat(path, pub.SerializeCompressed(), secret); err != nil {
		t.Fatal(err)
	}
	ex, err := ExtractDumpLines(path, p.PrivKeyWIFVersion)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ex.HDSeed(); ok {
		t.Fatal("pre-HD wallet.dat must not report an HD seed")
	}
}
