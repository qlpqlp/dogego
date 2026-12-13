package falcon

// Negative-path known-answer tests: malformed keys and signatures with
// the accept/reject verdict recorded from the reference C
// implementation (see tools/genkat/negative.go). The Go implementation
// must reproduce every verdict, and byte-identical output for the
// accepted cases.

import (
	"bytes"
	"testing"
)

type negCase struct {
	Kind    string `json:"kind"`
	Logn    uint   `json:"logn"`
	Desc    string `json:"desc"`
	PubKey  string `json:"pubkey"`
	PrivKey string `json:"privkey"`
	Msg     string `json:"msg"`
	Sig     string `json:"sig"`
	Expect  string `json:"expect"`
	Out     string `json:"out"`
}

type negKAT struct {
	Cases []negCase `json:"cases"`
}

func goVerdict1024(t *testing.T, kind string, pub, priv, msg, sig []byte) (string, []byte) {
	t.Helper()
	switch kind {
	case "verify":
		var pk PublicKey
		copy(pk[:], pub)
		if err := pk.Verify(CompressedSignature(sig), msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "verifyct":
		var pk PublicKey
		copy(pk[:], pub)
		var ct CTSignature
		copy(ct[:], sig)
		if err := pk.VerifyCTSignature(ct, msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "convert":
		cs := CompressedSignature(sig)
		ct, err := cs.ConvertToCT()
		if err != nil {
			return "reject", nil
		}
		return "ok", ct[:]
	case "sign":
		var sk PrivateKey
		copy(sk[:], priv)
		out, err := sk.SignCompressed(msg)
		if err != nil {
			return "reject", nil
		}
		return "ok", out
	}
	t.Fatalf("unknown kind %q", kind)
	return "", nil
}

func goVerdict512(t *testing.T, kind string, pub, priv, msg, sig []byte) (string, []byte) {
	t.Helper()
	switch kind {
	case "verify":
		var pk Det512PublicKey
		copy(pk[:], pub)
		if err := pk.Verify(Det512CompressedSignature(sig), msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "verifyct":
		var pk Det512PublicKey
		copy(pk[:], pub)
		var ct Det512CTSignature
		copy(ct[:], sig)
		if err := pk.VerifyCTSignature(ct, msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "convert":
		cs := Det512CompressedSignature(sig)
		ct, err := cs.ConvertToCT()
		if err != nil {
			return "reject", nil
		}
		return "ok", ct[:]
	case "sign":
		var sk Det512PrivateKey
		copy(sk[:], priv)
		out, err := sk.SignCompressed(msg)
		if err != nil {
			return "reject", nil
		}
		return "ok", out
	}
	t.Fatalf("unknown kind %q", kind)
	return "", nil
}

func TestNegativeKAT(t *testing.T) {
	var kat negKAT
	loadJSON(t, "negative.json", &kat)
	if len(kat.Cases) == 0 {
		t.Fatal("no negative vectors")
	}
	nOK := 0
	for _, c := range kat.Cases {
		pub := mustHex(t, c.PubKey)
		priv := mustHex(t, c.PrivKey)
		msg := mustHex(t, c.Msg)
		sig := mustHex(t, c.Sig)

		var verdict string
		var out []byte
		switch c.Logn {
		case 10:
			verdict, out = goVerdict1024(t, c.Kind, pub, priv, msg, sig)
		case 9:
			verdict, out = goVerdict512(t, c.Kind, pub, priv, msg, sig)
		default:
			t.Fatalf("bad logn %d", c.Logn)
		}

		if verdict != c.Expect {
			t.Errorf("logn=%d %s %q: Go says %s, C says %s",
				c.Logn, c.Kind, c.Desc, verdict, c.Expect)
			continue
		}
		if verdict == "ok" {
			nOK++
			if !bytes.Equal(out, mustHex(t, c.Out)) {
				t.Errorf("logn=%d %s %q: accepted but output differs",
					c.Logn, c.Kind, c.Desc)
			}
		}
	}
	t.Logf("%d cases, %d accepted, all verdicts match C", len(kat.Cases), nOK)
}
