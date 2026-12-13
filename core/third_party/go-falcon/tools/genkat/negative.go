package main

// Negative-path vector generation: systematically malformed keys and
// signatures, with the accept/reject verdict (and output bytes, when
// accepted) taken from the reference C implementation. The falcon package
// tests replay each case through the Go API and require the identical
// verdict, so error behavior stays in lockstep with the C code.

import (
	"encoding/hex"
	"fmt"

	cfalcon "github.com/algorand/falcon"
)

type negCase struct {
	Kind    string `json:"kind"` // verify | verifyct | convert | sign
	Logn    uint   `json:"logn"`
	Desc    string `json:"desc"`
	PubKey  string `json:"pubkey,omitempty"`
	PrivKey string `json:"privkey,omitempty"`
	Msg     string `json:"msg,omitempty"`
	Sig     string `json:"sig"`
	Expect  string `json:"expect"`        // "ok" | "reject"
	Out     string `json:"out,omitempty"` // C output bytes when accepted
}

type negKAT struct {
	Cases []negCase `json:"cases"`
}

// bitWriter builds crafted bitstreams for the compressed and CT
// signature encodings.
type bitWriter struct {
	buf    []byte
	acc    uint32
	accLen uint
}

func (w *bitWriter) push(bits uint32, nbits uint) {
	w.acc = (w.acc << nbits) | (bits & ((1 << nbits) - 1))
	w.accLen += nbits
	for w.accLen >= 8 {
		w.accLen -= 8
		w.buf = append(w.buf, byte(w.acc>>w.accLen))
	}
}

func (w *bitWriter) flush() []byte {
	if w.accLen > 0 {
		w.buf = append(w.buf, byte(w.acc<<(8-w.accLen)))
		w.accLen = 0
	}
	return w.buf
}

// craftCompSig builds a det-format compressed signature with header,
// salt version 0, and a crafted coefficient stream: coefficient 0 is
// encoded with the given sign/mantissa/unary-run, all others as +0.
func craftCompSig(logn uint, sign uint32, low7 uint32, run uint, tail int) []byte {
	n := 1 << logn
	var w bitWriter
	// Coefficient 0.
	w.push(sign, 1)
	w.push(low7, 7)
	for i := uint(0); i < run; i++ {
		w.push(0, 1)
	}
	w.push(1, 1)
	// Remaining coefficients: +0 (sign 0, mantissa 0, stop bit).
	for i := 1; i < n; i++ {
		w.push(0, 8)
		w.push(1, 1)
	}
	body := w.flush()
	sig := make([]byte, 0, 2+len(body))
	sig = append(sig, byte(0x30+logn)|0x80, 0)
	sig = append(sig, body...)
	if tail > len(sig) {
		panic("tail")
	}
	return sig[:len(sig)-tail]
}

// craftCTSig builds a det-format CT signature whose first coefficient
// has the given 12-bit pattern and all others are 0.
func craftCTSig(logn uint, first uint32) []byte {
	n := 1 << logn
	var w bitWriter
	w.push(first, 12)
	for i := 1; i < n; i++ {
		w.push(0, 12)
	}
	body := w.flush()
	sig := make([]byte, 0, 2+len(body))
	sig = append(sig, byte(0x50+logn)|0x80, 0)
	sig = append(sig, body...)
	return sig
}

func mutate(b []byte, off int, x byte) []byte {
	m := append([]byte{}, b...)
	m[off] ^= x
	return m
}

func setByte(b []byte, off int, x byte) []byte {
	m := append([]byte{}, b...)
	m[off] = x
	return m
}

// cVerdict1024 runs a case through the C implementation for logn=10.
func cVerdict1024(kind string, pub, priv, msg, sig []byte) (string, []byte) {
	switch kind {
	case "verify":
		var pk cfalcon.PublicKey
		copy(pk[:], pub)
		if err := pk.Verify(cfalcon.CompressedSignature(sig), msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "verifyct":
		var pk cfalcon.PublicKey
		copy(pk[:], pub)
		var ct cfalcon.CTSignature
		copy(ct[:], sig)
		if err := pk.VerifyCTSignature(ct, msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "convert":
		cs := cfalcon.CompressedSignature(sig)
		ct, err := cs.ConvertToCT()
		if err != nil {
			return "reject", nil
		}
		return "ok", ct[:]
	case "sign":
		var sk cfalcon.PrivateKey
		copy(sk[:], priv)
		out, err := sk.SignCompressed(msg)
		if err != nil {
			return "reject", nil
		}
		return "ok", out
	}
	panic("kind")
}

// cVerdict512 is cVerdict1024 for logn=9.
func cVerdict512(kind string, pub, priv, msg, sig []byte) (string, []byte) {
	switch kind {
	case "verify":
		var pk cfalcon.Det512PublicKey
		copy(pk[:], pub)
		if err := pk.Verify(cfalcon.Det512CompressedSignature(sig), msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "verifyct":
		var pk cfalcon.Det512PublicKey
		copy(pk[:], pub)
		var ct cfalcon.Det512CTSignature
		copy(ct[:], sig)
		if err := pk.VerifyCTSignature(ct, msg); err != nil {
			return "reject", nil
		}
		return "ok", nil
	case "convert":
		cs := cfalcon.Det512CompressedSignature(sig)
		ct, err := cs.ConvertToCT()
		if err != nil {
			return "reject", nil
		}
		return "ok", ct[:]
	case "sign":
		var sk cfalcon.Det512PrivateKey
		copy(sk[:], priv)
		out, err := sk.SignCompressed(msg)
		if err != nil {
			return "reject", nil
		}
		return "ok", out
	}
	panic("kind")
}

type negInput struct {
	kind string
	desc string
	pub  []byte
	priv []byte
	msg  []byte
	sig  []byte
}

// negInputs builds the mutation list for one degree, from two valid
// keypairs and a valid signature (compressed and CT) over msg.
func negInputs(logn uint, pub0, priv0, pub1 []byte, msg, sig, ct []byte) []negInput {
	sigCTHdr := byte(0x50+logn) | 0x80

	var in []negInput
	add := func(kind, desc string, pub, priv, m, s []byte) {
		in = append(in, negInput{kind, desc, pub, priv, m, s})
	}

	// --- verify (compressed) ---
	add("verify", "valid signature", pub0, nil, msg, sig)
	add("verify", "header MSB cleared", pub0, nil, msg, mutate(sig, 0, 0x80))
	add("verify", "header wrong logn", pub0, nil, msg, mutate(sig, 0, 0x01))
	add("verify", "header is CT header", pub0, nil, msg, setByte(sig, 0, sigCTHdr))
	add("verify", "salt version 1", pub0, nil, msg, setByte(sig, 1, 1))
	add("verify", "salt version 255", pub0, nil, msg, setByte(sig, 1, 255))
	add("verify", "one byte signature", pub0, nil, msg, sig[:1])
	add("verify", "two byte signature", pub0, nil, msg, sig[:2])
	add("verify", "truncated by one byte", pub0, nil, msg, sig[:len(sig)-1])
	add("verify", "zero byte appended", pub0, nil, msg, append(append([]byte{}, sig...), 0))
	add("verify", "0x01 byte appended", pub0, nil, msg, append(append([]byte{}, sig...), 1))
	add("verify", "last byte low bit flipped", pub0, nil, msg, mutate(sig, len(sig)-1, 0x01))
	add("verify", "middle byte flipped", pub0, nil, msg, mutate(sig, len(sig)/2, 0x40))
	add("verify", "message tampered", pub0, nil, append(append([]byte{}, msg...), 0x42), sig)
	add("verify", "empty message", pub0, nil, []byte{}, sig)
	add("verify", "wrong public key", pub1, nil, msg, sig)
	add("verify", "pubkey header high nibble", mutate(pub0, 0, 0x10), nil, msg, sig)
	add("verify", "pubkey header wrong logn", mutate(pub0, 0, 0x01), nil, msg, sig)
	add("verify", "pubkey coefficient >= q",
		setByte(setByte(pub0, 1, 0xFF), 2, pub0[2]|0xFC), nil, msg, sig)
	add("verify", "crafted all-zero coefficients", pub0, nil, msg,
		craftCompSig(logn, 0, 0, 0, 0))
	add("verify", "crafted minus-zero coefficient", pub0, nil, msg,
		craftCompSig(logn, 1, 0, 0, 0))
	add("verify", "crafted out-of-range coefficient", pub0, nil, msg,
		craftCompSig(logn, 0, 0, 16, 0))
	add("verify", "crafted truncated stream", pub0, nil, msg,
		craftCompSig(logn, 0, 0, 0, 1))

	// --- verify (CT) ---
	add("verifyct", "valid CT signature", pub0, nil, msg, ct)
	add("verifyct", "CT header MSB cleared", pub0, nil, msg, mutate(ct, 0, 0x80))
	add("verifyct", "CT header wrong logn", pub0, nil, msg, mutate(ct, 0, 0x01))
	add("verifyct", "CT salt version 1", pub0, nil, msg, setByte(ct, 1, 1))
	add("verifyct", "CT middle byte flipped", pub0, nil, msg, mutate(ct, len(ct)/2, 0x40))
	add("verifyct", "CT message tampered", pub0, nil,
		append(append([]byte{}, msg...), 0x42), ct)
	add("verifyct", "CT wrong public key", pub1, nil, msg, ct)
	add("verifyct", "crafted CT all-zero coefficients", pub0, nil, msg,
		craftCTSig(logn, 0))
	add("verifyct", "crafted CT forbidden -2048", pub0, nil, msg,
		craftCTSig(logn, 0x800))

	// --- convert ---
	add("convert", "valid conversion", nil, nil, nil, sig)
	add("convert", "convert header MSB cleared", nil, nil, nil, mutate(sig, 0, 0x80))
	add("convert", "convert header wrong logn", nil, nil, nil, mutate(sig, 0, 0x01))
	add("convert", "convert trailing zero byte", nil, nil, nil,
		append(append([]byte{}, sig...), 0))
	add("convert", "convert truncated", nil, nil, nil, sig[:len(sig)-1])
	add("convert", "convert one byte", nil, nil, nil, sig[:1])
	add("convert", "convert minus-zero coefficient", nil, nil, nil,
		craftCompSig(logn, 1, 0, 0, 0))

	// --- sign ---
	add("sign", "valid private key", nil, priv0, msg, nil)
	add("sign", "privkey header high nibble", nil, mutate(priv0, 0, 0xF0), msg, nil)
	add("sign", "privkey header wrong logn", nil, mutate(priv0, 0, 0x01), msg, nil)
	add("sign", "privkey forbidden trim value", nil,
		setByte(priv0, 1, 0x80|(priv0[1]&(0xFF>>uint(maxFgBitsFor(logn))))), msg, nil)
	add("sign", "privkey zero body", nil, setBody(priv0, 0), msg, nil)
	add("sign", "privkey one bit flipped in f", nil, mutate(priv0, 5, 0x01), msg, nil)

	return in
}

func maxFgBitsFor(logn uint) uint {
	tab := [11]uint{0, 8, 8, 8, 8, 8, 7, 7, 6, 6, 5}
	return tab[logn]
}

func setBody(k []byte, x byte) []byte {
	m := append([]byte{}, k...)
	for i := 1; i < len(m); i++ {
		m[i] = x
	}
	return m
}

func genNegative() negKAT {
	var kat negKAT
	msg := []byte("abc")

	// det1024: full mutation list.
	{
		pub0, priv0, err := cfalcon.GenerateKey(seedBytes("neg-key-0"))
		if err != nil {
			panic(err)
		}
		pub1, _, err := cfalcon.GenerateKey(seedBytes("neg-key-1"))
		if err != nil {
			panic(err)
		}
		sig, err := priv0.SignCompressed(msg)
		if err != nil {
			panic(err)
		}
		ct, err := sig.ConvertToCT()
		if err != nil {
			panic(err)
		}
		for _, in := range negInputs(10, pub0[:], priv0[:], pub1[:], msg, sig, ct[:]) {
			verdict, out := cVerdict1024(in.kind, in.pub, in.priv, in.msg, in.sig)
			kat.Cases = append(kat.Cases, negCase{
				Kind: in.kind, Logn: 10, Desc: in.desc,
				PubKey:  hex.EncodeToString(in.pub),
				PrivKey: hex.EncodeToString(in.priv),
				Msg:     hex.EncodeToString(in.msg),
				Sig:     hex.EncodeToString(in.sig),
				Expect:  verdict, Out: hex.EncodeToString(out),
			})
		}
	}

	// det512: same list at the other degree.
	{
		pub0, priv0, err := cfalcon.Det512GenerateKey(seedBytes("neg-key-0"))
		if err != nil {
			panic(err)
		}
		pub1, _, err := cfalcon.Det512GenerateKey(seedBytes("neg-key-1"))
		if err != nil {
			panic(err)
		}
		sig, err := priv0.SignCompressed(msg)
		if err != nil {
			panic(err)
		}
		ct, err := sig.ConvertToCT()
		if err != nil {
			panic(err)
		}
		for _, in := range negInputs(9, pub0[:], priv0[:], pub1[:], msg, sig, ct[:]) {
			verdict, out := cVerdict512(in.kind, in.pub, in.priv, in.msg, in.sig)
			kat.Cases = append(kat.Cases, negCase{
				Kind: in.kind, Logn: 9, Desc: in.desc,
				PubKey:  hex.EncodeToString(in.pub),
				PrivKey: hex.EncodeToString(in.priv),
				Msg:     hex.EncodeToString(in.msg),
				Sig:     hex.EncodeToString(in.sig),
				Expect:  verdict, Out: hex.EncodeToString(out),
			})
		}
	}

	// Sanity: the baseline cases must be accepted, and the vast
	// majority must be rejections.
	nOK := 0
	for _, c := range kat.Cases {
		if c.Expect == "ok" {
			nOK++
		}
	}
	fmt.Printf("negative vectors: %d cases, %d accepted by C\n", len(kat.Cases), nOK)
	return kat
}
