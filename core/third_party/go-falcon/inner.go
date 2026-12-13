package falcon

// Deterministic-mode wrappers, transliterated from deterministic.c.tmpl
// and the relevant parts of falcon.c. These are shared by the det1024
// and det512 public APIs.

import "errors"

var (
	// ErrSignFail is returned when signing fails.
	ErrSignFail = errors.New("falcon: sign failed")
	// ErrVerifyFail is returned when a signature is invalid.
	ErrVerifyFail = errors.New("falcon: verify failed")
	// ErrConvertFail is returned when a compressed signature cannot be
	// converted to CT form.
	ErrConvertFail = errors.New("falcon: convert to CT failed")
	// ErrFormat is returned when a key or signature is malformed.
	ErrFormat = errors.New("falcon: invalid format")
)

// signCompressedInner implements falcon_detN_sign_compressed: fully
// deterministic signing with the internal RNG seeded from
// SHAKE256(logn || privkey || msg) and the fixed versioned salt.
// saltVersion is the variant's current salt version, applied by the
// public wrapper exactly as deterministic512.c and deterministic1024.c
// apply their own FALCON_DETN_CURRENT_SALT_VERSION.
func signCompressedInner(logn uint, saltVersion byte, privkey, msg []byte) ([]byte, error) {
	n := 1 << logn

	if privkey[0] != byte(0x50+logn) {
		return nil, ErrFormat
	}

	// Deterministic RNG: SHAKE256(logn || privkey || msg), in output
	// mode. The signing loop re-seeds its ChaCha20 PRNG from this
	// stream on every restart. Reset zeroes the permutation state,
	// which was absorbed from the private key.
	detrng := newShake([]byte{byte(logn)}, privkey, msg)
	defer detrng.Reset()

	// Decode the private key: f, g (trimmed width per degree), F
	// (8 bits); recompute G. All four are wiped on return; they do
	// not escape this call.
	f := make([]int8, n)
	g := make([]int8, n)
	F := make([]int8, n)
	G := make([]int8, n)
	defer wipe(f)
	defer wipe(g)
	defer wipe(F)
	defer wipe(G)
	u := 1
	v := trimI8Decode(f, logn, maxFgBits[logn], privkey[u:])
	if v == 0 {
		return nil, ErrFormat
	}
	u += v
	v = trimI8Decode(g, logn, maxFgBits[logn], privkey[u:])
	if v == 0 {
		return nil, ErrFormat
	}
	u += v
	v = trimI8Decode(F, logn, 8, privkey[u:])
	if v == 0 {
		return nil, ErrFormat
	}
	u += v
	if u != len(privkey) {
		return nil, ErrFormat
	}
	if !completePrivate(G, f, g, F, logn) {
		return nil, ErrFormat
	}

	// Hash SHAKE256(salt || msg) to a point, with the fixed salt for
	// the variant's current salt version.
	hm := make([]uint16, n)
	hashToPoint(logn, saltVersion, msg, hm)

	// Sample the signature.
	sv := make([]int16, n)
	if err := signDyn(sv, detrng, f, g, F, G, hm, logn); err != nil {
		return nil, err
	}

	// Encode: deterministic header (compressed | 0x80), salt version
	// byte, compressed coefficients. The available room matches the
	// salted format's maximum minus the 40-byte salt plus the version
	// byte.
	sig := make([]byte, signatureMaxSize(logn))
	sig[0] = byte(0x30+logn) | 0x80
	sig[1] = saltVersion
	w := compEncode(sig[2:], sv, logn)
	if w == 0 {
		return nil, ErrSignFail
	}
	return sig[:2+w], nil
}

// verifyInner implements falcon_detN_verify_compressed / _verify_ct
// (header checks done by the caller; sig excludes nothing - full
// deterministic-format signature).
func verifyInner(logn uint, pubkey, sig []byte, ct bool, msg []byte) error {
	n := 1 << logn

	if len(sig) < 2 {
		return ErrVerifyFail
	}
	if pubkey[0] != byte(logn) {
		return ErrFormat
	}

	// Decode public key.
	h := make([]uint16, n)
	if modqDecode(h, logn, pubkey[1:]) != len(pubkey)-1 {
		return ErrFormat
	}

	// Decode signature coefficients; the encoding must consume the
	// signature exactly.
	sv := make([]int16, n)
	if ct {
		v := trimI16Decode(sv, logn, maxSigBits[logn], sig[2:])
		if v == 0 || 2+v != len(sig) {
			return ErrVerifyFail
		}
	} else {
		if len(sig) > signatureMaxSize(logn) {
			return ErrVerifyFail
		}
		v := compDecode(sv, logn, sig[2:])
		if v == 0 || 2+v != len(sig) {
			return ErrVerifyFail
		}
	}

	// Hash message to a point, using the salt version from the
	// signature, and verify.
	toNttMonty(h, logn)
	hm := make([]uint16, n)
	hashToPoint(logn, sig[1], msg, hm)
	if !verifyRaw(hm, sv, h, logn) {
		return ErrVerifyFail
	}
	return nil
}

// convertToCTInner implements falcon_detN_convert_compressed_to_ct.
func convertToCTInner(logn uint, sig []byte) ([]byte, error) {
	n := 1 << logn

	if len(sig) < 2 {
		return nil, ErrConvertFail
	}
	if sig[0] != byte(0x30+logn)|0x80 {
		return nil, ErrConvertFail
	}
	coeffs := make([]int16, n)
	v := compDecode(coeffs, logn, sig[2:])
	if v == 0 || v != len(sig)-2 {
		return nil, ErrConvertFail
	}

	out := make([]byte, ctSignatureSize(logn))
	out[0] = byte(0x50+logn) | 0x80
	out[1] = sig[1]
	if trimI16Encode(out[2:], coeffs, logn, maxSigBits[logn]) == 0 {
		return nil, ErrConvertFail
	}
	return out, nil
}
