package falcon

import (
	"crypto/rand"
	"io"
)

// Classic Falcon-512 compressed signatures: header 0x39, a 40-byte
// nonce, then the variable-length compressed s2. This is the encoding
// liboqs Falcon-512 verifies. It is not the deterministic wrapper
// (header with the high bit set, one-byte salt version) and it is not
// the fixed-length FN-DSA encoding.

const classicLogN512 = 9

func classicSigMax(logn uint) int {
	return ((((11 << logn) + (101 >> (10 - logn))) + 7) >> 3) + 41
}

// Generate512 returns a Falcon-512 key pair in the reference encoding
// (public key 897 bytes, header 0x09; private key header 0x59).
// An empty seed draws a fresh 48-byte seed from the OS RNG. A non-empty
// seed is expanded with SHAKE256, so the same seed always yields the
// same key pair.
func Generate512(seed []byte) (pub, priv []byte, err error) {
	if len(seed) == 0 {
		seed = make([]byte, 48)
		if _, err = io.ReadFull(rand.Reader, seed); err != nil {
			return nil, nil, err
		}
		defer wipe(seed)
	}
	return generateKeyInner(classicLogN512, seed)
}

// Sign512 signs msg with a Falcon-512 private key and returns a
// classic compressed signature. msg is hashed as-is (no domain string).
func Sign512(priv, msg []byte) ([]byte, error) {
	return sign512(priv, msg, rand.Reader)
}

func sign512(priv, msg []byte, rng io.Reader) ([]byte, error) {
	logn := uint(classicLogN512)
	n := 1 << logn
	if len(priv) == 0 || priv[0] != byte(0x50+logn) {
		return nil, ErrFormat
	}
	if rng == nil {
		rng = rand.Reader
	}

	f := make([]int8, n)
	g := make([]int8, n)
	F := make([]int8, n)
	G := make([]int8, n)
	defer wipe(f)
	defer wipe(g)
	defer wipe(F)
	defer wipe(G)

	u := 1
	v := trimI8Decode(f, logn, maxFgBits[logn], priv[u:])
	if v == 0 {
		return nil, ErrFormat
	}
	u += v
	v = trimI8Decode(g, logn, maxFgBits[logn], priv[u:])
	if v == 0 {
		return nil, ErrFormat
	}
	u += v
	v = trimI8Decode(F, logn, 8, priv[u:])
	if v == 0 {
		return nil, ErrFormat
	}
	u += v
	if u != len(priv) {
		return nil, ErrFormat
	}
	if !completePrivate(G, f, g, F, logn) {
		return nil, ErrFormat
	}

	hm := make([]uint16, n)
	sv := make([]int16, n)
	defer wipe(hm)
	defer wipe(sv)
	bodyMax := classicSigMax(logn) - 41
	for attempt := 0; attempt < 64; attempt++ {
		var nonce [40]byte
		if _, err := io.ReadFull(rng, nonce[:]); err != nil {
			return nil, err
		}
		hashToPointBytes(logn, nonce[:], msg, hm)
		if err := signDyn(sv, rng, f, g, F, G, hm, logn); err != nil {
			return nil, err
		}
		body := make([]byte, bodyMax)
		w := compEncode(body, sv, logn)
		if w == 0 {
			continue
		}
		sig := make([]byte, 41+w)
		sig[0] = byte(0x30 + logn)
		copy(sig[1:41], nonce[:])
		copy(sig[41:], body[:w])
		if !classicSelfCheck(f, g, logn, sig, msg) {
			continue
		}
		return sig, nil
	}
	return nil, ErrSignFail
}

// classicSelfCheck rebuilds the public key from f and g and runs the
// same verifier a reveal will use. A candidate that does not verify is
// discarded.
func classicSelfCheck(f, g []int8, logn uint, sig, msg []byte) bool {
	n := 1 << logn
	h := make([]uint16, n)
	if !computePublic(h, f, g, logn) {
		return false
	}
	pub := make([]byte, publicKeySize(logn))
	pub[0] = byte(logn)
	if modqEncode(pub[1:], h, logn) != len(pub)-1 {
		return false
	}
	return Verify512(pub, sig, msg)
}

// Verify512 reports whether sig is a classic compressed Falcon-512
// signature of msg under pub. The compressed body must be consumed
// exactly. Padded trailing zeros are rejected.
func Verify512(pub, sig, msg []byte) bool {
	logn := uint(classicLogN512)
	n := 1 << logn
	if len(pub) != publicKeySize(logn) || pub[0] != byte(logn) {
		return false
	}
	if len(sig) < 41 || len(sig) > classicSigMax(logn) || sig[0] != byte(0x30+logn) {
		return false
	}
	h := make([]uint16, n)
	if modqDecode(h, logn, pub[1:]) != len(pub)-1 {
		return false
	}
	sv := make([]int16, n)
	if v := compDecode(sv, logn, sig[41:]); v == 0 || v != len(sig)-41 {
		return false
	}
	toNttMonty(h, logn)
	hm := make([]uint16, n)
	hashToPointBytes(logn, sig[1:41], msg, hm)
	return verifyRaw(hm, sv, h, logn)
}
