package falcon

// Known-answer tests against vectors generated from the reference C
// implementation (github.com/algorand/falcon) by tools/genkat. Every
// comparison is exact byte (or integer) equality: deterministic Falcon
// forbids any divergence, so a mismatch of a single bit is a failure.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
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
	Logn           uint     `json:"logn"`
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
	Mu     string `json:"mu"`
	ISigma string `json:"isigma"`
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

func loadJSON(t *testing.T, name string, v interface{}) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("missing KAT file (run tools/genkat): %v", err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("bad KAT file %s: %v", name, err)
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex in KAT: %v", err)
	}
	return b
}

// newTestPRNG seeds a prng from SHAKE256(seed), the same construction
// the KAT generator uses on the C side.
func newTestPRNG(t *testing.T, seed []byte) *prng {
	t.Helper()
	p := new(prng)
	if err := p.init(newShake(seed)); err != nil {
		t.Fatalf("prng init: %v", err)
	}
	return p
}

func TestSizesKAT(t *testing.T) {
	for _, name := range []string{"det1024.json", "det512.json"} {
		var kat detKAT
		loadJSON(t, name, &kat)
		if got := publicKeySize(kat.Logn); got != kat.PublicKeySize {
			t.Errorf("%s: publicKeySize(%d) = %d, C says %d",
				name, kat.Logn, got, kat.PublicKeySize)
		}
		if got := privateKeySize(kat.Logn); got != kat.PrivateKeySize {
			t.Errorf("%s: privateKeySize(%d) = %d, C says %d",
				name, kat.Logn, got, kat.PrivateKeySize)
		}
		if got := ctSignatureSize(kat.Logn); got != kat.CTSigSize {
			t.Errorf("%s: ctSignatureSize(%d) = %d, C says %d",
				name, kat.Logn, got, kat.CTSigSize)
		}
		for _, k := range kat.Keys {
			for _, s := range k.Signatures {
				if len(s.SigCompressed)/2 > signatureMaxSize(kat.Logn) {
					t.Errorf("%s: compressed signature longer than max size", name)
				}
			}
		}
	}
}

func TestSaltKAT(t *testing.T) {
	var kat innerKAT
	loadJSON(t, "inner.json", &kat)
	if len(kat.Salt) == 0 {
		t.Fatal("no salt vectors")
	}
	for _, v := range kat.Salt {
		want := mustHex(t, v.Salt)
		got := writeSalt(v.Logn, byte(v.Version))
		if !bytes.Equal(got[:], want) {
			t.Errorf("writeSalt(%d, %d) = %x, want %x",
				v.Logn, v.Version, got, want)
		}
	}
}

func TestPrngKAT(t *testing.T) {
	var kat innerKAT
	loadJSON(t, "inner.json", &kat)
	if len(kat.Prng) == 0 {
		t.Fatal("no prng vectors")
	}
	for _, v := range kat.Prng {
		p := newTestPRNG(t, mustHex(t, v.Seed))
		for i := range v.U64 {
			want64, err := strconv.ParseUint(v.U64[i], 16, 64)
			if err != nil {
				t.Fatalf("bad u64 in KAT: %v", err)
			}
			if got := p.getU64(); got != want64 {
				t.Fatalf("seed %s: u64[%d] = %016x, want %016x",
					v.Seed, i, got, want64)
			}
			if got := p.getU8(); got != byte(v.U8[i]) {
				t.Fatalf("seed %s: u8[%d] = %02x, want %02x",
					v.Seed, i, got, v.U8[i])
			}
		}
	}
}

func TestGaussian0KAT(t *testing.T) {
	var kat innerKAT
	loadJSON(t, "inner.json", &kat)
	if len(kat.Gaussian0) == 0 {
		t.Fatal("no gaussian0 vectors")
	}
	for _, v := range kat.Gaussian0 {
		p := newTestPRNG(t, mustHex(t, v.Seed))
		for i, want := range v.Samples {
			if got := gaussian0(p); got != want {
				t.Fatalf("seed %s: sample[%d] = %d, want %d",
					v.Seed, i, got, want)
			}
		}
	}
}

func TestHashToPointKAT(t *testing.T) {
	var kat innerKAT
	loadJSON(t, "inner.json", &kat)
	if len(kat.HashToPoint) == 0 {
		t.Fatal("no hashToPoint vectors")
	}
	for _, v := range kat.HashToPoint {
		c := make([]uint16, 1<<v.Logn)
		hashToPoint(v.Logn, byte(v.SaltVersion), mustHex(t, v.Msg), c)
		for i := range c {
			if c[i] != v.Coeffs[i] {
				t.Fatalf("logn=%d msg=%s: coeff[%d] = %d, want %d",
					v.Logn, v.Msg, i, c[i], v.Coeffs[i])
			}
		}
	}
}

func TestSamplerZKAT(t *testing.T) {
	var kat innerKAT
	loadJSON(t, "inner.json", &kat)
	if len(kat.SamplerZ) == 0 {
		t.Fatal("no samplerz vectors")
	}
	for _, v := range kat.SamplerZ {
		var sc samplerContext
		if err := sc.p.init(newShake(mustHex(t, v.Seed))); err != nil {
			t.Fatal(err)
		}
		sc.sigmaMin = fprSigmaMin(v.Logn)
		for i, cs := range v.Cases {
			mu, err := strconv.ParseUint(cs.Mu, 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			isigma, err := strconv.ParseUint(cs.ISigma, 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			z := samplerZ(&sc, mu, isigma)
			if z != cs.Z {
				t.Fatalf("logn=%d case[%d]: z = %d, want %d", v.Logn, i, z, cs.Z)
			}
		}
	}
}

func TestGenerateKeyKAT(t *testing.T) {
	var kat detKAT
	loadJSON(t, "det1024.json", &kat)
	for _, k := range kat.Keys {
		pub, priv, err := GenerateKey(mustHex(t, k.Seed))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !bytes.Equal(pub[:], mustHex(t, k.PublicKey)) {
			t.Fatalf("seed %s: public key mismatch", k.Seed)
		}
		if !bytes.Equal(priv[:], mustHex(t, k.PrivateKey)) {
			t.Fatalf("seed %s: private key mismatch", k.Seed)
		}
	}
}

func TestDet512GenerateKeyKAT(t *testing.T) {
	var kat detKAT
	loadJSON(t, "det512.json", &kat)
	for _, k := range kat.Keys {
		pub, priv, err := Det512GenerateKey(mustHex(t, k.Seed))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !bytes.Equal(pub[:], mustHex(t, k.PublicKey)) {
			t.Fatalf("seed %s: public key mismatch", k.Seed)
		}
		if !bytes.Equal(priv[:], mustHex(t, k.PrivateKey)) {
			t.Fatalf("seed %s: private key mismatch", k.Seed)
		}
	}
}

func TestSignCompressedKAT(t *testing.T) {
	var kat detKAT
	loadJSON(t, "det1024.json", &kat)
	for _, k := range kat.Keys {
		var priv PrivateKey
		copy(priv[:], mustHex(t, k.PrivateKey))
		for _, s := range k.Signatures {
			sig, err := priv.SignCompressed(mustHex(t, s.Msg))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !bytes.Equal(sig, mustHex(t, s.SigCompressed)) {
				t.Fatalf("msg %s: signature mismatch", s.Msg)
			}
		}
	}
}

func TestDet512SignCompressedKAT(t *testing.T) {
	var kat detKAT
	loadJSON(t, "det512.json", &kat)
	for _, k := range kat.Keys {
		var priv Det512PrivateKey
		copy(priv[:], mustHex(t, k.PrivateKey))
		for _, s := range k.Signatures {
			sig, err := priv.SignCompressed(mustHex(t, s.Msg))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !bytes.Equal(sig, mustHex(t, s.SigCompressed)) {
				t.Fatalf("msg %s: signature mismatch", s.Msg)
			}
		}
	}
}

func TestConvertToCTKAT(t *testing.T) {
	var kat detKAT
	loadJSON(t, "det1024.json", &kat)
	for _, k := range kat.Keys {
		for _, s := range k.Signatures {
			cs := CompressedSignature(mustHex(t, s.SigCompressed))
			ct, err := cs.ConvertToCT()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !bytes.Equal(ct[:], mustHex(t, s.SigCT)) {
				t.Fatalf("msg %s: CT signature mismatch", s.Msg)
			}
		}
	}
}

func TestVerifyKAT(t *testing.T) {
	var kat detKAT
	loadJSON(t, "det1024.json", &kat)
	for _, k := range kat.Keys {
		var pub PublicKey
		copy(pub[:], mustHex(t, k.PublicKey))
		for _, s := range k.Signatures {
			msg := mustHex(t, s.Msg)
			sig := CompressedSignature(mustHex(t, s.SigCompressed))
			if err := pub.Verify(sig, msg); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			var ct CTSignature
			copy(ct[:], mustHex(t, s.SigCT))
			if err := pub.VerifyCTSignature(ct, msg); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			// A tampered message must be rejected.
			bad := append([]byte{}, msg...)
			bad = append(bad, 0x42)
			if err := pub.Verify(sig, bad); err == nil {
				t.Fatalf("msg %s: tampered message accepted", s.Msg)
			}
		}
	}
}

func TestSaltVersionKAT(t *testing.T) {
	var kat detKAT
	loadJSON(t, "det1024.json", &kat)
	for _, k := range kat.Keys {
		for _, s := range k.Signatures {
			sig := CompressedSignature(mustHex(t, s.SigCompressed))
			if int(sig.SaltVersion()) != s.SaltVersion {
				t.Errorf("salt version = %d, want %d",
					sig.SaltVersion(), s.SaltVersion)
			}
			if sig[0] != sigCompressedHeader1024 {
				t.Errorf("compressed header = %02x, want %02x",
					sig[0], sigCompressedHeader1024)
			}
			var ct CTSignature
			copy(ct[:], mustHex(t, s.SigCT))
			if ct[0] != sigCTHeader1024 {
				t.Errorf("CT header = %02x, want %02x", ct[0], sigCTHeader1024)
			}
		}
	}
	var kat512 detKAT
	loadJSON(t, "det512.json", &kat512)
	for _, k := range kat512.Keys {
		for _, s := range k.Signatures {
			sig := Det512CompressedSignature(mustHex(t, s.SigCompressed))
			if sig[0] != sigCompressedHeader512 {
				t.Errorf("compressed header = %02x, want %02x",
					sig[0], sigCompressedHeader512)
			}
			ct := mustHex(t, s.SigCT)
			if ct[0] != sigCTHeader512 {
				t.Errorf("CT header = %02x, want %02x", ct[0], sigCTHeader512)
			}
		}
	}
}
