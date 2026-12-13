package falcon

import (
	"errors"
	"testing"
)

// naiveS2H computes s2*h mod X^n+1 mod q by direct negacyclic
// convolution in 64-bit integers, independent of the NTT code under
// test. The result is reduced into [0, q-1].
func naiveS2H(h []uint16, s2 []int16, logn uint) []uint16 {
	n := 1 << logn
	acc := make([]int64, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			p := int64(s2[i]) * int64(h[j])
			if k := i + j; k >= n {
				acc[k-n] -= p
			} else {
				acc[k] += p
			}
		}
	}
	out := make([]uint16, n)
	for i, v := range acc {
		v %= q
		if v < 0 {
			v += q
		}
		out[i] = uint16(v)
	}
	return out
}

// TestCoeffsKAT unpacks every KAT public key and CT signature to
// coefficients, round-trips them through the encoders, and checks
// s1 = c - s2*h against a naive negacyclic convolution done outside
// the NTT machinery.
func TestCoeffsKAT(t *testing.T) {
	for _, name := range []string{"det1024.json", "det512.json"} {
		var kat detKAT
		loadJSON(t, name, &kat)
		logn := kat.Logn
		n := 1 << logn
		for ki, k := range kat.Keys {
			pub := mustHex(t, k.PublicKey)

			h := make([]uint16, n)
			if err := pubkeyCoeffsInner(h, logn, pub); err != nil {
				t.Fatalf("%s key %d: pubkey coeffs: %v", name, ki, err)
			}
			reenc := make([]byte, len(pub)-1)
			if modqEncode(reenc, h, logn) != len(reenc) {
				t.Fatalf("%s key %d: re-encoding h failed", name, ki)
			}
			for i := range reenc {
				if reenc[i] != pub[1+i] {
					t.Fatalf("%s key %d: h round-trip differs at byte %d", name, ki, i)
				}
			}

			for si, s := range k.Signatures {
				ct := mustHex(t, s.SigCT)
				msg := mustHex(t, s.Msg)

				s2 := make([]int16, n)
				if err := s2CoeffsInner(s2, logn, ct); err != nil {
					t.Fatalf("%s key %d sig %d: s2 coeffs: %v", name, ki, si, err)
				}
				reencSig := make([]byte, len(ct)-2)
				if trimI16Encode(reencSig, s2, logn, maxSigBits[logn]) != len(reencSig) {
					t.Fatalf("%s key %d sig %d: re-encoding s2 failed", name, ki, si)
				}
				for i := range reencSig {
					if reencSig[i] != ct[2+i] {
						t.Fatalf("%s key %d sig %d: s2 round-trip differs at byte %d",
							name, ki, si, i)
					}
				}

				c := make([]uint16, n)
				hashToPoint(logn, byte(s.SaltVersion), msg, c)

				s1 := make([]int16, n)
				if err := s1CoeffsInner(s1, h, c, s2, logn); err != nil {
					t.Fatalf("%s key %d sig %d: s1 coeffs: %v", name, ki, si, err)
				}

				// Independent check of the defining relation
				// c = s1 + s2*h mod X^n+1 mod q.
				s2h := naiveS2H(h, s2, logn)
				for i := 0; i < n; i++ {
					v := (int64(s1[i]) + int64(s2h[i])) % q
					if v < 0 {
						v += q
					}
					if uint16(v) != c[i] {
						t.Fatalf("%s key %d sig %d: s1+s2*h != c at coeff %d",
							name, ki, si, i)
					}
					if s1[i] < -(q/2) || s1[i] > q/2 {
						t.Fatalf("%s key %d sig %d: s1[%d] = %d out of [-q/2, q/2]",
							name, ki, si, i, s1[i])
					}
				}
			}
		}
	}
}

// TestCoefficientsAPI exercises the exported det1024 and det512
// coefficient wrappers, including the unprefixed det1024 aliases and
// the error paths.
func TestCoefficientsAPI(t *testing.T) {
	seed := []byte("go-falcon coefficients test seed")
	msg := []byte("coefficient message")

	t.Run("det1024", func(t *testing.T) {
		pk, sk, err := Det1024GenerateKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := sk.SignCompressed(msg)
		if err != nil {
			t.Fatal(err)
		}
		ct, err := sig.ConvertToCT()
		if err != nil {
			t.Fatal(err)
		}

		h, err := pk.Coefficients()
		if err != nil {
			t.Fatalf("Coefficients: %v", err)
		}
		s2, err := ct.S2Coefficients()
		if err != nil {
			t.Fatalf("S2Coefficients: %v", err)
		}
		c := HashToPointCoefficients(msg, ct.SaltVersion())
		if c != Det1024HashToPointCoefficients(msg, ct.SaltVersion()) {
			t.Fatal("HashToPointCoefficients alias disagrees")
		}
		s1, err := S1Coefficients(h, c, s2)
		if err != nil {
			t.Fatalf("S1Coefficients: %v", err)
		}
		s1p, err := Det1024S1Coefficients(h, c, s2)
		if err != nil || s1p != s1 {
			t.Fatal("Det1024S1Coefficients alias disagrees")
		}

		var badPk Det1024PublicKey
		for i := range badPk {
			badPk[i] = 0xFF // every 14-bit coefficient decodes >= q
		}
		if _, err := badPk.Coefficients(); !errors.Is(err, ErrPubkeyCoefficientsFail) {
			t.Fatalf("bad pubkey: got %v, want ErrPubkeyCoefficientsFail", err)
		}
		badCT := ct
		badCT[0] ^= 0x80
		if _, err := badCT.S2Coefficients(); !errors.Is(err, ErrS2CoefficientsFail) {
			t.Fatalf("bad CT header: got %v, want ErrS2CoefficientsFail", err)
		}
		badS2 := s2
		badS2[0] += 5000 // wrecks s1, so (s1, s2) is no longer short
		if _, err := S1Coefficients(h, c, badS2); !errors.Is(err, ErrS1CoefficientsFail) {
			t.Fatalf("long vector: got %v, want ErrS1CoefficientsFail", err)
		}
	})

	t.Run("det512", func(t *testing.T) {
		pk, sk, err := Det512GenerateKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := sk.SignCompressed(msg)
		if err != nil {
			t.Fatal(err)
		}
		ct, err := sig.ConvertToCT()
		if err != nil {
			t.Fatal(err)
		}

		h, err := pk.Coefficients()
		if err != nil {
			t.Fatalf("Coefficients: %v", err)
		}
		s2, err := ct.S2Coefficients()
		if err != nil {
			t.Fatalf("S2Coefficients: %v", err)
		}
		c := Det512HashToPointCoefficients(msg, ct.SaltVersion())
		if _, err := Det512S1Coefficients(h, c, s2); err != nil {
			t.Fatalf("Det512S1Coefficients: %v", err)
		}

		badCT := ct
		badCT[0] ^= 0x80
		if _, err := badCT.S2Coefficients(); !errors.Is(err, ErrS2CoefficientsFail) {
			t.Fatalf("bad CT header: got %v, want ErrS2CoefficientsFail", err)
		}
	})
}
