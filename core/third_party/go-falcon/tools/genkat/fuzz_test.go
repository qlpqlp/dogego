package main

// Differential fuzzing: arbitrary signature and message bytes are run
// through both the C reference and the Go implementation, which must
// agree on every accept/reject verdict (and on the output bytes of
// accepted conversions). A panic in the Go code also fails the fuzz.
//
// Run with: go test -fuzz=FuzzVerifyDiff -fuzztime=60s

import (
	"bytes"
	"sync"
	"testing"

	cfalcon "github.com/algorand/falcon"
	gofalcon "github.com/nullun/go-falcon"
)

var fuzzOnce sync.Once
var fuzzCPub cfalcon.PublicKey
var fuzzGPub gofalcon.PublicKey
var fuzzSig []byte
var fuzzCT []byte

func fuzzSetup(t testing.TB) {
	fuzzOnce.Do(func() {
		seed := []byte("genkat-fuzz-key")
		cPub, cPriv, err := cfalcon.GenerateKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		gPub, _, err := gofalcon.GenerateKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(cPub[:], gPub[:]) {
			t.Fatal("C and Go public keys differ")
		}
		fuzzCPub = cPub
		fuzzGPub = gPub
		sig, err := cPriv.SignCompressed([]byte("fuzz"))
		if err != nil {
			t.Fatal(err)
		}
		fuzzSig = sig
		ct, err := sig.ConvertToCT()
		if err != nil {
			t.Fatal(err)
		}
		fuzzCT = ct[:]
	})
}

func FuzzVerifyDiff(f *testing.F) {
	fuzzSetup(f)
	f.Add([]byte("fuzz"), fuzzSig)
	f.Add([]byte("fuzz"), fuzzCT)
	f.Add([]byte{}, []byte{})
	f.Add([]byte("x"), []byte{0xBA, 0x00})
	f.Add([]byte("fuzz"), fuzzSig[:len(fuzzSig)-3])

	f.Fuzz(func(t *testing.T, msg []byte, sig []byte) {
		fuzzSetup(t)

		// Compressed verification parity.
		var cErr, gErr error
		if len(sig) > 0 {
			cErr = fuzzCPub.Verify(cfalcon.CompressedSignature(sig), msg)
		} else {
			cErr = fuzzCPub.Verify(nil, msg)
		}
		gErr = fuzzGPub.Verify(gofalcon.CompressedSignature(sig), msg)
		if (cErr == nil) != (gErr == nil) {
			t.Fatalf("verify verdict mismatch: C=%v Go=%v (sig=%x msg=%x)",
				cErr, gErr, sig, msg)
		}

		// CT verification parity (fixed-size input).
		if len(sig) >= cfalcon.CTSignatureSize {
			var cct cfalcon.CTSignature
			var gct gofalcon.CTSignature
			copy(cct[:], sig)
			copy(gct[:], sig)
			cErr = fuzzCPub.VerifyCTSignature(cct, msg)
			gErr = fuzzGPub.VerifyCTSignature(gct, msg)
			if (cErr == nil) != (gErr == nil) {
				t.Fatalf("verifyct verdict mismatch: C=%v Go=%v", cErr, gErr)
			}
		}

		// Conversion parity, including output bytes.
		if len(sig) > 0 {
			cs := cfalcon.CompressedSignature(sig)
			cct, cErr := cs.ConvertToCT()
			gs := gofalcon.CompressedSignature(sig)
			gct, gErr := gs.ConvertToCT()
			if (cErr == nil) != (gErr == nil) {
				t.Fatalf("convert verdict mismatch: C=%v Go=%v (sig=%x)",
					cErr, gErr, sig)
			}
			if cErr == nil && !bytes.Equal(cct[:], gct[:]) {
				t.Fatalf("convert output mismatch (sig=%x)", sig)
			}
		}
	})
}

func FuzzSaltVersionDiff(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0xBA})
	f.Add([]byte{0xBA, 0x07, 0x00})
	f.Fuzz(func(t *testing.T, sig []byte) {
		c := cfalcon.CompressedSignature(sig).SaltVersion()
		g := gofalcon.CompressedSignature(sig).SaltVersion()
		if c != g {
			t.Fatalf("salt version mismatch: C=%d Go=%d", c, g)
		}
	})
}
