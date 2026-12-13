package falcon

// Coefficient-inspection API, transliterated from the *_coeffs
// functions of deterministic.c.tmpl: unpacking a public key or CT
// signature to polynomial coefficients, hashing a message to a point,
// and recomputing s1 = c - s2*h. These are shared by the det1024 and
// det512 public wrappers in falcon.go.

import "errors"

var (
	// ErrKeygenFail is returned when key generation fails.
	ErrKeygenFail = errors.New("falcon: keygen failed")
	// ErrPubkeyCoefficientsFail is returned when a public key cannot be
	// unpacked to coefficients.
	ErrPubkeyCoefficientsFail = errors.New("falcon: pubkey coefficients failed")
	// ErrS1CoefficientsFail is returned when the recomputed (s1, s2)
	// vector is not short enough to constitute a valid signature.
	ErrS1CoefficientsFail = errors.New("falcon: computing S1 coefficients failed")
	// ErrS2CoefficientsFail is returned when a CT signature cannot be
	// unpacked to coefficients.
	ErrS2CoefficientsFail = errors.New("falcon: computing S2 coefficients failed")
)

// pubkeyCoeffsInner implements falcon_detN_pubkey_coeffs: decode the
// public key bytes into coefficients in [0, q-1]. Like the C code, it
// does not inspect the header byte; the modq decoding must consume the
// key exactly.
func pubkeyCoeffsInner(h []uint16, logn uint, pubkey []byte) error {
	if modqDecode(h, logn, pubkey[1:]) != len(pubkey)-1 {
		return ErrPubkeyCoefficientsFail
	}
	return nil
}

// s2CoeffsInner implements falcon_detN_s2_coeffs: decode a CT-format
// signature's coefficient bytes. Compressed signatures are not
// accepted, matching the C code.
func s2CoeffsInner(s2 []int16, logn uint, sig []byte) error {
	if sig[0] != byte(0x50+logn)|0x80 {
		return ErrS2CoefficientsFail
	}
	if trimI16Decode(s2, logn, maxSigBits[logn], sig[2:]) != len(sig)-2 {
		return ErrS2CoefficientsFail
	}
	return nil
}

// s1CoeffsInner implements falcon_detN_s1_coeffs: compute
// s1 = c - s2*h mod phi mod q, normalized into [-q/2, q/2], and check
// that the aggregate (s1, s2) vector is short. The computation mirrors
// verifyRaw with the subtraction in the opposite direction (s1 rather
// than -s1).
func s1CoeffsInner(s1 []int16, h, c []uint16, s2 []int16, logn uint) error {
	n := 1 << logn

	hNtt := make([]uint16, n)
	copy(hNtt, h)
	toNttMonty(hNtt, logn)

	// Reduce s2 elements modulo q.
	tt := make([]uint16, n)
	for u := 0; u < n; u++ {
		w := uint32(int32(s2[u]))
		w += q & -(w >> 31)
		tt[u] = uint16(w)
	}

	// Compute s1 = c - s2*h mod phi mod q.
	mqNTT(tt, logn)
	mqPolyMontymulNTT(tt, hNtt, logn)
	mqINTT(tt, logn)
	for u := 0; u < n; u++ {
		tt[u] = uint16(mqSub(uint32(c[u]), uint32(tt[u])))
	}

	// Normalize s1 into [-q/2, q/2].
	for u := 0; u < n; u++ {
		w := int32(tt[u])
		w -= int32(q & -(((q >> 1) - uint32(w)) >> 31))
		s1[u] = int16(w)
	}

	if !isShort(s1, s2, logn) {
		return ErrS1CoefficientsFail
	}
	return nil
}
