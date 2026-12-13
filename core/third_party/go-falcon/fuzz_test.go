package falcon

// Robustness fuzzing (no cgo required): arbitrary inputs must never
// panic, and mutated valid signatures must never verify. Differential
// fuzzing against the C reference lives in tools/genkat.
//
// Run with: go test -fuzz=FuzzVerifyRobust -fuzztime=30s

import (
	"sync"
	"testing"
)

var fuzzOnce sync.Once
var fuzzPub PublicKey
var fuzzSig CompressedSignature

func fuzzSetup(t testing.TB) {
	fuzzOnce.Do(func() {
		pub, priv, err := GenerateKey([]byte("go-falcon-fuzz-key"))
		if err != nil {
			t.Fatal(err)
		}
		fuzzPub = pub
		sig, err := priv.SignCompressed([]byte("fuzz"))
		if err != nil {
			t.Fatal(err)
		}
		fuzzSig = sig
	})
}

func FuzzVerifyRobust(f *testing.F) {
	fuzzSetup(f)
	f.Add([]byte("fuzz"), []byte(fuzzSig))
	f.Add([]byte{}, []byte{})
	f.Add([]byte("x"), []byte{0xBA, 0x00})

	f.Fuzz(func(t *testing.T, msg []byte, sig []byte) {
		fuzzSetup(t)
		// Must never panic; a mutated signature must never verify.
		err := fuzzPub.Verify(CompressedSignature(sig), msg)
		if err == nil {
			if string(msg) != "fuzz" || string(sig) != string(fuzzSig) {
				t.Fatalf("mutated signature accepted (sig=%x msg=%x)", sig, msg)
			}
		}
		cs := CompressedSignature(sig)
		_, _ = cs.ConvertToCT()
		_ = cs.SaltVersion()
		if len(sig) >= CTSignatureSize {
			var ct CTSignature
			copy(ct[:], sig)
			_ = fuzzPub.VerifyCTSignature(ct, msg)
		}
	})
}
