package falcon

// Key pair generation, transliterated from the reference keygen.c
// (Zf(keygen)) and falcon.c (falcon_keygen_make). The keygen RNG draws
// 64-bit values directly from the SHAKE256 stream (little-endian):
// FALCON_KG_CHACHA20 is NOT enabled in the reference build (the
// "#define" in config.h sits inside the comment block), precisely to
// keep seed-to-key reproducibility with the historical KAT vectors.

import (
	"encoding/binary"
	"io"
)

// keygenRng yields 64-bit values from the seeding SHAKE256 stream,
// mirroring get_rng_u64 with FALCON_KG_CHACHA20 = 0. Values are
// consumed as successive little-endian words of buffered SHAKE reads,
// so the values produced are identical to reading 8 bytes at a time
// while avoiding a heap allocation per call. The buffer holds
// seed-derived stream material; keygen wipes it on return.
type keygenRng struct {
	r   io.Reader
	buf [512]byte
	pos int // next unread byte in buf[:n]
	n   int // valid bytes in buf
	err error
}

func (kr *keygenRng) getU64() uint64 {
	if kr.n-kr.pos < 8 {
		m, err := io.ReadFull(kr.r, kr.buf[:])
		if err != nil {
			kr.err = err
		}
		kr.pos, kr.n = 0, m
		if m < 8 {
			return 0
		}
	}
	v := binary.LittleEndian.Uint64(kr.buf[kr.pos:])
	kr.pos += 8
	return v
}

// mkgauss samples one value from the keygen Gaussian distribution
// (sigma = 1.17*sqrt(q/(2*N))); for logn < 10, it sums 2^(10-logn)
// samples from the N=1024 table. Consumes two u64 per table sample.
func mkgauss(rng *keygenRng, logn uint) int32 {
	g := 1 << (10 - logn)
	val := int32(0)
	for u := 0; u < g; u++ {
		// First value: random sign, and whether the value is zero.
		r := rng.getU64()
		neg := uint32(r >> 63)
		r &= ^(uint64(1) << 63)
		f := uint32((r - gauss1024_12289[0]) >> 63)

		// Find the first table element not greater than a fresh
		// 63-bit random value (constant-time full-table scan).
		v := uint32(0)
		r = rng.getU64()
		r &= ^(uint64(1) << 63)
		for k := uint32(1); k < uint32(len(gauss1024_12289)); k++ {
			t := uint32((r-gauss1024_12289[k])>>63) ^ 1
			v |= k & -(t & (f ^ 1))
			f |= t
		}

		v = (v ^ -neg) + neg
		val += int32(v)
	}
	return val
}

// polySmallMkgauss fills f with Gaussian values in [-127, 127],
// ensuring the resultant with X^N+1 is odd (sum of coefficients is
// odd).
func polySmallMkgauss(rng *keygenRng, f []int8, logn uint) {
	n := 1 << logn
	mod2 := uint32(0)
	for u := 0; u < n; u++ {
		for {
			s := mkgauss(rng, logn)
			if s < -127 || s > 127 {
				continue
			}
			if u == n-1 {
				if (mod2 ^ uint32(s&1)) == 0 {
					continue
				}
			} else {
				mod2 ^= uint32(s & 1)
			}
			f[u] = int8(s)
			break
		}
	}
}

// polySmallSqnorm computes the squared norm of a small polynomial,
// saturated to 2^32-1.
func polySmallSqnorm(f []int8, logn uint) uint32 {
	n := 1 << logn
	var s, ng uint32
	for u := 0; u < n; u++ {
		z := int32(f[u])
		s += uint32(z * z)
		ng |= s
	}
	return s | -(ng >> 31)
}

func polySmallToFp(x []fpr, f []int8, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		x[u] = fprOf(int64(f[u]))
	}
}

// keygen generates a key pair: f, g, F (private) and h (public), for
// the given degree, drawing randomness directly from the SHAKE256
// stream. Bit-exact port of Zf(keygen).
func keygen(rng io.Reader, logn uint) (f, g, F []int8, h []uint16, err error) {
	n := 1 << logn

	rc := &keygenRng{r: rng}
	defer wipe(rc.buf[:])

	// f, g, F and h are return values; the caller owns wiping them.
	// The FFT scratch holds key-derived values and is wiped here.
	f = make([]int8, n)
	g = make([]int8, n)
	h = make([]uint16, n)
	rt1 := make([]fpr, n)
	rt2 := make([]fpr, n)
	rt3 := make([]fpr, n>>1)
	defer wipe(rt1)
	defer wipe(rt2)
	defer wipe(rt3)

	for {
		polySmallMkgauss(rc, f, logn)
		polySmallMkgauss(rc, g, logn)

		// All coefficients must fit the trimmed encoding width.
		lim := int8(1 << (maxFgBits[logn] - 1))
		ok := true
		for u := 0; u < n; u++ {
			if f[u] >= lim || f[u] <= -lim || g[u] >= lim || g[u] <= -lim {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}

		// ||(g, -f)|| must not exceed 1.17*sqrt(q) (squared: 16822.41,
		// and the norm is integral).
		normf := polySmallSqnorm(f, logn)
		normg := polySmallSqnorm(g, logn)
		norm := (normf + normg) | -((normf | normg) >> 31)
		if norm >= 16823 {
			continue
		}

		// The orthogonalized vector must also be small:
		// (q*adj(f)/(f*adj(f)+g*adj(g)), q*adj(g)/(...)).
		polySmallToFp(rt1, f, logn)
		polySmallToFp(rt2, g, logn)
		fft(rt1, logn)
		fft(rt2, logn)
		polyInvnorm2FFT(rt3, rt1, rt2, logn)
		polyAdjFFT(rt1, logn)
		polyAdjFFT(rt2, logn)
		polyMulConst(rt1, fprQ, logn)
		polyMulConst(rt2, fprQ, logn)
		polyMulAutoadjFFT(rt1, rt3, logn)
		polyMulAutoadjFFT(rt2, rt3, logn)
		ifft(rt1, logn)
		ifft(rt2, logn)
		bnorm := fprZero
		for u := 0; u < n; u++ {
			bnorm = fprAdd(bnorm, fprSqr(rt1[u]))
			bnorm = fprAdd(bnorm, fprSqr(rt2[u]))
		}
		if fprLt(bnorm, fprBnormMax) == 0 {
			continue
		}

		// Public key h = g/f mod X^N+1 mod q; requires f invertible.
		if !computePublic(h, f, g, logn) {
			continue
		}

		// Solve the NTRU equation for F (and G, which is not kept in
		// the encoded key: signing recomputes it, so the copy returned
		// here is wiped immediately).
		lim2 := int32(1<<(8-1)) - 1
		var G []int8
		var ok2 bool
		F, G, ok2 = solveNTRU(logn, f, g, lim2)
		wipe(G)
		if !ok2 {
			continue
		}

		return f, g, F, h, nil
	}
}

// generateKeyInner implements falcon_detN_keygen seeded with
// shake256_init_prng_from_seed(seed): it produces the encoded private
// and public keys.
func generateKeyInner(logn uint, seed []byte) (pub, priv []byte, err error) {
	// The SHAKE object is retained so its permutation state (absorbed
	// from the seed) can be reset; keygenRng's read buffer is wiped by
	// keygen itself.
	rng := newShake(seed)
	defer rng.Reset()
	f, g, F, h, err := keygen(rng, logn)
	if err != nil {
		return nil, nil, err
	}
	// h is public; f, g, F are the raw private key and are wiped once
	// encoded into priv (the caller owns wiping priv in turn).
	defer wipe(f)
	defer wipe(g)
	defer wipe(F)

	priv = make([]byte, privateKeySize(logn))
	// The encode failures below are unreachable for coefficients keygen
	// accepted, but the partially encoded key must still be wiped on
	// those paths (the returns set the named priv to nil, so the buffer
	// is captured here as an argument).
	defer func(buf []byte) {
		if err != nil {
			wipe(buf)
		}
	}(priv)
	priv[0] = byte(0x50 + logn)
	u := 1
	v := trimI8Encode(priv[u:], f, logn, maxFgBits[logn])
	if v == 0 {
		return nil, nil, ErrKeygenFail
	}
	u += v
	v = trimI8Encode(priv[u:], g, logn, maxFgBits[logn])
	if v == 0 {
		return nil, nil, ErrKeygenFail
	}
	u += v
	v = trimI8Encode(priv[u:], F, logn, 8)
	if v == 0 {
		return nil, nil, ErrKeygenFail
	}
	u += v
	if u != len(priv) {
		return nil, nil, ErrKeygenFail
	}

	pub = make([]byte, publicKeySize(logn))
	pub[0] = byte(logn)
	if modqEncode(pub[1:], h, logn) != len(pub)-1 {
		return nil, nil, ErrKeygenFail
	}
	return pub, priv, nil
}

// computePublic computes h = g/f mod X^N+1 mod q; returns false if f
// is not invertible mod q (port of Zf(compute_public) in vrfy.c).
func computePublic(h []uint16, f, g []int8, logn uint) bool {
	n := 1 << logn
	tt := make([]uint16, n) // NTT of the secret f
	defer wipe(tt)
	for u := 0; u < n; u++ {
		tt[u] = uint16(mqConvSmall(int32(f[u])))
		h[u] = uint16(mqConvSmall(int32(g[u])))
	}
	mqNTT(h, logn)
	mqNTT(tt, logn)
	for u := 0; u < n; u++ {
		if tt[u] == 0 {
			return false
		}
		h[u] = uint16(mqDiv12289(uint32(h[u]), uint32(tt[u])))
	}
	mqINTT(h, logn)
	return true
}
