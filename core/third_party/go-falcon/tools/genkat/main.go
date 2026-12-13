// genkat generates known-answer test vectors for the deterministic
// Falcon implementation, by running the reference C code from
// github.com/algorand/falcon (via cgo). The vectors are consumed by the
// tests of the root falcon package, which require byte-for-byte equality
// between the pure Go implementation and the C reference.
//
// Modes:
//
//	genkat -mode gen [-out DIR]   regenerate the KAT files (default)
//	genkat -mode diff -n COUNT    differential check: random seeds and
//	                              messages, C vs Go, byte-for-byte
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"

	cfalcon "github.com/algorand/falcon"
	gofalcon "github.com/nullun/go-falcon"
)

type sigKAT struct {
	Msg           string `json:"msg"`
	SigCompressed string `json:"sigCompressed"`
	SigCT         string `json:"sigCt"`
	SaltVersion   int    `json:"saltVersion"`
}

type keyKAT struct {
	Seed       string   `json:"seed"`
	PublicKey  string   `json:"publicKey"`
	PrivateKey string   `json:"privateKey"`
	Signatures []sigKAT `json:"signatures"`
}

type detKAT struct {
	Logn           int      `json:"logn"`
	PublicKeySize  int      `json:"publicKeySize"`
	PrivateKeySize int      `json:"privateKeySize"`
	CTSigSize      int      `json:"ctSignatureSize"`
	Keys           []keyKAT `json:"keys"`
}

type prngKAT struct {
	Seed string   `json:"seed"`
	U64  []string `json:"u64"`
	U8   []int    `json:"u8"`
}

type gauss0KAT struct {
	Seed    string  `json:"seed"`
	Samples []int32 `json:"samples"`
}

type samplerzCase struct {
	Mu     string `json:"mu"`     // IEEE-754 binary64 bits, hex
	ISigma string `json:"isigma"` // IEEE-754 binary64 bits, hex
	Z      int32  `json:"z"`
}

type samplerzKAT struct {
	Seed  string         `json:"seed"`
	Logn  uint           `json:"logn"`
	Cases []samplerzCase `json:"cases"`
}

type saltKAT struct {
	Logn    uint   `json:"logn"`
	Version int    `json:"version"`
	Salt    string `json:"salt"`
}

type h2pKAT struct {
	Logn        uint     `json:"logn"`
	SaltVersion int      `json:"saltVersion"`
	Msg         string   `json:"msg"`
	Coeffs      []uint16 `json:"coeffs"`
}

type innerKAT struct {
	Prng        []prngKAT     `json:"prng"`
	Gaussian0   []gauss0KAT   `json:"gaussian0"`
	SamplerZ    []samplerzKAT `json:"samplerz"`
	Salt        []saltKAT     `json:"salt"`
	HashToPoint []h2pKAT      `json:"hashToPoint"`
}

func seedBytes(label string) []byte {
	return []byte("go-falcon-kat:" + label)
}

func messages() [][]byte {
	long := make([]byte, 1000)
	for i := range long {
		long[i] = byte(i*3 + 7)
	}
	seq := make([]byte, 33)
	for i := range seq {
		seq[i] = byte(i)
	}
	return [][]byte{{}, []byte("abc"), seq, long}
}

func gen1024(seeds [][]byte) detKAT {
	kat := detKAT{
		Logn:           10,
		PublicKeySize:  cfalcon.PublicKeySize,
		PrivateKeySize: cfalcon.PrivateKeySize,
		CTSigSize:      cfalcon.CTSignatureSize,
	}
	for _, seed := range seeds {
		pub, priv, err := cfalcon.GenerateKey(seed)
		if err != nil {
			panic(err)
		}
		kk := keyKAT{
			Seed:       hex.EncodeToString(seed),
			PublicKey:  hex.EncodeToString(pub[:]),
			PrivateKey: hex.EncodeToString(priv[:]),
		}
		for _, msg := range messages() {
			sig, err := priv.SignCompressed(msg)
			if err != nil {
				panic(err)
			}
			ct, err := sig.ConvertToCT()
			if err != nil {
				panic(err)
			}
			if err := pub.Verify(sig, msg); err != nil {
				panic(err)
			}
			if err := pub.VerifyCTSignature(ct, msg); err != nil {
				panic(err)
			}
			kk.Signatures = append(kk.Signatures, sigKAT{
				Msg:           hex.EncodeToString(msg),
				SigCompressed: hex.EncodeToString(sig),
				SigCT:         hex.EncodeToString(ct[:]),
				SaltVersion:   int(sig.SaltVersion()),
			})
		}
		kat.Keys = append(kat.Keys, kk)
	}
	return kat
}

func gen512(seeds [][]byte) detKAT {
	kat := detKAT{
		Logn:           9,
		PublicKeySize:  cfalcon.Det512PublicKeySize,
		PrivateKeySize: cfalcon.Det512PrivateKeySize,
		CTSigSize:      cfalcon.Det512CTSignatureSize,
	}
	for _, seed := range seeds {
		pub, priv, err := cfalcon.Det512GenerateKey(seed)
		if err != nil {
			panic(err)
		}
		kk := keyKAT{
			Seed:       hex.EncodeToString(seed),
			PublicKey:  hex.EncodeToString(pub[:]),
			PrivateKey: hex.EncodeToString(priv[:]),
		}
		for _, msg := range messages() {
			sig, err := priv.SignCompressed(msg)
			if err != nil {
				panic(err)
			}
			ct, err := sig.ConvertToCT()
			if err != nil {
				panic(err)
			}
			if err := pub.Verify(sig, msg); err != nil {
				panic(err)
			}
			if err := pub.VerifyCTSignature(ct, msg); err != nil {
				panic(err)
			}
			kk.Signatures = append(kk.Signatures, sigKAT{
				Msg:           hex.EncodeToString(msg),
				SigCompressed: hex.EncodeToString(sig),
				SigCT:         hex.EncodeToString(ct[:]),
				SaltVersion:   int(sig.SaltVersion()),
			})
		}
		kat.Keys = append(kat.Keys, kk)
	}
	return kat
}

func genInner() innerKAT {
	var kat innerKAT

	// PRNG streams: enough (u64, u8) pairs to cross several ChaCha20
	// buffer refills (each refill produces 512 bytes; a (u64, u8) pair
	// consumes 9 bytes).
	for i := 0; i < 3; i++ {
		seed := seedBytes(fmt.Sprintf("prng-%d", i))
		u64s, u8s := cPrngStream(seed, 200)
		pk := prngKAT{Seed: hex.EncodeToString(seed)}
		for j := range u64s {
			pk.U64 = append(pk.U64, fmt.Sprintf("%016x", u64s[j]))
			pk.U8 = append(pk.U8, int(u8s[j]))
		}
		kat.Prng = append(kat.Prng, pk)
	}

	for i := 0; i < 3; i++ {
		seed := seedBytes(fmt.Sprintf("gauss0-%d", i))
		kat.Gaussian0 = append(kat.Gaussian0, gauss0KAT{
			Seed:    hex.EncodeToString(seed),
			Samples: cGaussian0(seed, 256),
		})
	}

	// SamplerZ: (mu, isigma) inputs spanning typical signing ranges.
	// sigma lies in (sigma_min, sigma_max=1.8205), so isigma in
	// roughly (0.549, 0.783); mu can be any real (centers from the
	// ffSampling recursion).
	for _, logn := range []uint{9, 10} {
		seed := seedBytes(fmt.Sprintf("samplerz-%d", logn))
		var mus, isigmas []uint64
		muVals := []float64{
			0.0, 0.5, -0.5, 1.25, -1.25, 3.75, -7.5,
			12345.75, -12345.75, 0.0078125, -0.0078125,
			2047.984375, -1023.015625,
		}
		isVals := []float64{
			0.55, 0.60, 0.65, 0.70, 0.75, 0.78,
			0.5625, 0.6875, 0.71875, 0.578125,
			0.762939453125, 0.599853515625, 0.68115234375,
		}
		for i := 0; i < 64; i++ {
			mus = append(mus, math.Float64bits(muVals[i%len(muVals)]))
			isigmas = append(isigmas, math.Float64bits(isVals[i%len(isVals)]))
		}
		zs := cSamplerZ(seed, logn, mus, isigmas)
		sk := samplerzKAT{Seed: hex.EncodeToString(seed), Logn: logn}
		for i := range zs {
			sk.Cases = append(sk.Cases, samplerzCase{
				Mu:     fmt.Sprintf("%016x", mus[i]),
				ISigma: fmt.Sprintf("%016x", isigmas[i]),
				Z:      zs[i],
			})
		}
		kat.SamplerZ = append(kat.SamplerZ, sk)
	}

	for _, logn := range []uint{9, 10} {
		for _, v := range []byte{0, 1, 7} {
			kat.Salt = append(kat.Salt, saltKAT{
				Logn:    logn,
				Version: int(v),
				Salt:    hex.EncodeToString(cWriteSalt(logn, v)),
			})
		}
	}

	for _, msg := range messages() {
		c1024 := cfalcon.HashToPointCoefficients(msg, 0)
		kat.HashToPoint = append(kat.HashToPoint, h2pKAT{
			Logn: 10, SaltVersion: 0,
			Msg:    hex.EncodeToString(msg),
			Coeffs: c1024[:],
		})
		c512 := cfalcon.Det512HashToPointCoefficients(msg, 0)
		kat.HashToPoint = append(kat.HashToPoint, h2pKAT{
			Logn: 9, SaltVersion: 0,
			Msg:    hex.EncodeToString(msg),
			Coeffs: c512[:],
		})
	}

	return kat
}

func writeJSON(dir, name string, v any) {
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		panic(err)
	}
	data = append(data, '\n')
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0644); err != nil {
		panic(err)
	}
	fmt.Printf("wrote %s (%d bytes)\n", path, len(data))
}

// diff runs the C and Go implementations side by side on random seeds
// and messages, and requires byte-for-byte identical results.
func diff(count int) int {
	fails := 0
	for i := 0; i < count; i++ {
		seed := make([]byte, 48)
		if _, err := rand.Read(seed); err != nil {
			panic(err)
		}
		msg := make([]byte, 1+i*13%700)
		if _, err := rand.Read(msg); err != nil {
			panic(err)
		}

		cPub, cPriv, err := cfalcon.GenerateKey(seed)
		if err != nil {
			panic(err)
		}
		gPub, gPriv, gerr := gofalcon.GenerateKey(seed)
		if gerr != nil {
			fmt.Printf("FAIL[%d] Go GenerateKey: %v\n", i, gerr)
			fails++
			continue
		}
		if !bytes.Equal(cPub[:], gPub[:]) || !bytes.Equal(cPriv[:], gPriv[:]) {
			fmt.Printf("FAIL[%d] keypair mismatch (seed=%x)\n", i, seed)
			fails++
			continue
		}

		cSig, err := cPriv.SignCompressed(msg)
		if err != nil {
			panic(err)
		}
		gSig, gerr := gPriv.SignCompressed(msg)
		if gerr != nil {
			fmt.Printf("FAIL[%d] Go SignCompressed: %v\n", i, gerr)
			fails++
			continue
		}
		if !bytes.Equal(cSig, gSig) {
			fmt.Printf("FAIL[%d] signature mismatch (seed=%x msg=%x)\n",
				i, seed, msg)
			fails++
			continue
		}

		cCT, err := cSig.ConvertToCT()
		if err != nil {
			panic(err)
		}
		gCT, gerr := gSig.ConvertToCT()
		if gerr != nil {
			fmt.Printf("FAIL[%d] Go ConvertToCT: %v\n", i, gerr)
			fails++
			continue
		}
		if !bytes.Equal(cCT[:], gCT[:]) {
			fmt.Printf("FAIL[%d] CT signature mismatch\n", i)
			fails++
			continue
		}

		if gerr := gPub.Verify(gofalcon.CompressedSignature(cSig), msg); gerr != nil {
			fmt.Printf("FAIL[%d] Go Verify of C signature: %v\n", i, gerr)
			fails++
			continue
		}

		// Coefficient APIs: h, s2, hash-to-point c, and recomputed s1
		// must match element for element.
		cH, err := cPub.Coefficients()
		if err != nil {
			panic(err)
		}
		gH, gerr := gPub.Coefficients()
		if gerr != nil || cH != [1024]uint16(gH) {
			fmt.Printf("FAIL[%d] pubkey coefficients mismatch (err=%v)\n", i, gerr)
			fails++
			continue
		}
		cS2, err := cCT.S2Coefficients()
		if err != nil {
			panic(err)
		}
		gS2, gerr := gCT.S2Coefficients()
		if gerr != nil || cS2 != [1024]int16(gS2) {
			fmt.Printf("FAIL[%d] s2 coefficients mismatch (err=%v)\n", i, gerr)
			fails++
			continue
		}
		cC := cfalcon.HashToPointCoefficients(msg, cCT.SaltVersion())
		gC := gofalcon.HashToPointCoefficients(msg, gCT.SaltVersion())
		if cC != [1024]uint16(gC) {
			fmt.Printf("FAIL[%d] hash-to-point coefficients mismatch\n", i)
			fails++
			continue
		}
		cS1, err := cfalcon.S1Coefficients(cH, cC, cS2)
		if err != nil {
			panic(err)
		}
		gS1, gerr := gofalcon.S1Coefficients(gH, gC, gS2)
		if gerr != nil || cS1 != [1024]int16(gS1) {
			fmt.Printf("FAIL[%d] s1 coefficients mismatch (err=%v)\n", i, gerr)
			fails++
			continue
		}
		fmt.Printf("ok[%d]\n", i)
	}
	if fails > 0 {
		fmt.Printf("%d/%d FAILED\n", fails, count)
		return 1
	}
	fmt.Printf("all %d iterations matched byte-for-byte\n", count)
	return 0
}

func main() {
	mode := flag.String("mode", "gen", "gen or diff")
	out := flag.String("out", "../../testdata", "output directory for KAT files")
	n := flag.Int("n", 20, "iterations for diff mode")
	flag.Parse()

	switch *mode {
	case "gen":
		if err := os.MkdirAll(*out, 0755); err != nil {
			panic(err)
		}
		seeds := [][]byte{
			seedBytes("keygen-1"),
			seedBytes("keygen-2"),
			seedBytes("keygen-3"),
		}
		writeJSON(*out, "det1024.json", gen1024(seeds))
		writeJSON(*out, "det512.json", gen512(seeds))
		writeJSON(*out, "inner.json", genInner())
		writeJSON(*out, "negative.json", genNegative())
	case "diff":
		os.Exit(diff(*n))
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		os.Exit(2)
	}
}
