package falcon

// Arithmetic modulo q = 12289 and the integer NTT, transliterated from
// the reference vrfy.c. All operations are plain integer code.

const (
	mqQ0I = 12287 // -1/q mod 2^16
	mqR   = 4091  // 2^16 mod q
	mqR2  = 10952 // 2^32 mod q
)

// mqConvSmall maps a signed small value to [0, q-1].
func mqConvSmall(x int32) uint32 {
	y := uint32(x)
	y += q & -(y >> 31)
	return y
}

func mqAdd(x, y uint32) uint32 {
	d := x + y - q
	d += q & -(d >> 31)
	return d
}

func mqSub(x, y uint32) uint32 {
	d := x - y
	d += q & -(d >> 31)
	return d
}

func mqRshift1(x uint32) uint32 {
	x += q & -(x & 1)
	return x >> 1
}

// mqMontymul computes x*y/R mod q (Montgomery multiplication).
func mqMontymul(x, y uint32) uint32 {
	z := x * y
	w := ((z * mqQ0I) & 0xFFFF) * q
	z = (z + w) >> 16
	z -= q
	z += q & -(z >> 31)
	return z
}

func mqMontysqr(x uint32) uint32 {
	return mqMontymul(x, x)
}

// mqDiv12289 computes x/y mod q via y^(q-2), addition chain for 12287.
func mqDiv12289(x, y uint32) uint32 {
	y0 := mqMontymul(y, mqR2)
	y1 := mqMontysqr(y0)
	y2 := mqMontymul(y1, y0)
	y3 := mqMontymul(y2, y1)
	y4 := mqMontysqr(y3)
	y5 := mqMontysqr(y4)
	y6 := mqMontysqr(y5)
	y7 := mqMontysqr(y6)
	y8 := mqMontysqr(y7)
	y9 := mqMontymul(y8, y2)
	y10 := mqMontymul(y9, y8)
	y11 := mqMontysqr(y10)
	y12 := mqMontysqr(y11)
	y13 := mqMontymul(y12, y9)
	y14 := mqMontysqr(y13)
	y15 := mqMontysqr(y14)
	y16 := mqMontymul(y15, y10)
	y17 := mqMontysqr(y16)
	y18 := mqMontymul(y17, y0)
	return mqMontymul(y18, x)
}

func mqNTT(a []uint16, logn uint) {
	n := 1 << logn
	t := n
	for m := 1; m < n; m <<= 1 {
		ht := t >> 1
		for i, j1 := 0, 0; i < m; i, j1 = i+1, j1+t {
			s := uint32(mqGMb[m+i])
			j2 := j1 + ht
			for j := j1; j < j2; j++ {
				u := uint32(a[j])
				v := mqMontymul(uint32(a[j+ht]), s)
				a[j] = uint16(mqAdd(u, v))
				a[j+ht] = uint16(mqSub(u, v))
			}
		}
		t = ht
	}
}

func mqINTT(a []uint16, logn uint) {
	n := 1 << logn
	t := 1
	m := n
	for m > 1 {
		hm := m >> 1
		dt := t << 1
		for i, j1 := 0, 0; i < hm; i, j1 = i+1, j1+dt {
			j2 := j1 + t
			s := uint32(mqIGMb[hm+i])
			for j := j1; j < j2; j++ {
				u := uint32(a[j])
				v := uint32(a[j+t])
				a[j] = uint16(mqAdd(u, v))
				w := mqSub(u, v)
				a[j+t] = uint16(mqMontymul(w, s))
			}
		}
		t = dt
		m = hm
	}

	ni := uint32(mqR)
	for m = n; m > 1; m >>= 1 {
		ni = mqRshift1(ni)
	}
	for u := 0; u < n; u++ {
		a[u] = uint16(mqMontymul(uint32(a[u]), ni))
	}
}

func mqPolyTomonty(f []uint16, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		f[u] = uint16(mqMontymul(uint32(f[u]), mqR2))
	}
}

func mqPolyMontymulNTT(f, g []uint16, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		f[u] = uint16(mqMontymul(uint32(f[u]), uint32(g[u])))
	}
}

func mqPolySub(f, g []uint16, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		f[u] = uint16(mqSub(uint32(f[u]), uint32(g[u])))
	}
}

func toNttMonty(h []uint16, logn uint) {
	mqNTT(h, logn)
	mqPolyTomonty(h, logn)
}

// l2bound holds the maximum allowed squared norm of the (s1, s2)
// vector, per degree (common.c).
var l2bound = [11]uint32{
	0, // unused
	101498,
	208714,
	428865,
	892039,
	1852696,
	3842630,
	7959734,
	16468416,
	34034726,
	70265242,
}

// isShort checks the aggregate l2-norm of (s1, s2), computed in 32 bits
// with saturation to 2^32-1.
func isShort(s1, s2 []int16, logn uint) bool {
	n := 1 << logn
	var s, ng uint32
	for u := 0; u < n; u++ {
		z := int32(s1[u])
		s += uint32(z * z)
		ng |= s
		z = int32(s2[u])
		s += uint32(z * z)
		ng |= s
	}
	s |= -(ng >> 31)
	return s <= l2bound[logn]
}

// isShortHalf is like isShort with the s1 contribution already
// accumulated (saturated) in sqn.
func isShortHalf(sqn uint32, s2 []int16, logn uint) bool {
	n := 1 << logn
	ng := -(sqn >> 31)
	for u := 0; u < n; u++ {
		z := int32(s2[u])
		sqn += uint32(z * z)
		ng |= sqn
	}
	sqn |= -(ng >> 31)
	return sqn <= l2bound[logn]
}

// verifyRaw checks a decoded signature: c0 is the hashed message, s2
// the signature polynomial, h the public key (NTT + Montgomery form).
func verifyRaw(c0 []uint16, s2 []int16, h []uint16, logn uint) bool {
	n := 1 << logn
	tt := make([]uint16, n)

	// Reduce s2 elements modulo q.
	for u := 0; u < n; u++ {
		w := uint32(int32(s2[u]))
		w += q & -(w >> 31)
		tt[u] = uint16(w)
	}

	// Compute -s1 = s2*h - c0 mod phi mod q.
	mqNTT(tt, logn)
	mqPolyMontymulNTT(tt, h, logn)
	mqINTT(tt, logn)
	mqPolySub(tt, c0, logn)

	// Normalize -s1 into [-q/2, q/2].
	s1 := make([]int16, n)
	for u := 0; u < n; u++ {
		w := int32(tt[u])
		w -= int32(q & -(((q >> 1) - uint32(w)) >> 31))
		s1[u] = int16(w)
	}

	return isShort(s1, s2, logn)
}

// completePrivate recomputes G = g*F/f mod phi mod q from the stored
// private key elements. Returns false if f is not invertible mod q or
// some coefficient of G is out of the [-127, +127] range.
func completePrivate(G, f, g, F []int8, logn uint) bool {
	n := 1 << logn
	// Both temporaries carry key-derived values (t1 ends up holding G).
	t1 := make([]uint16, n)
	t2 := make([]uint16, n)
	defer wipe(t1)
	defer wipe(t2)
	for u := 0; u < n; u++ {
		t1[u] = uint16(mqConvSmall(int32(g[u])))
		t2[u] = uint16(mqConvSmall(int32(F[u])))
	}
	mqNTT(t1, logn)
	mqNTT(t2, logn)
	mqPolyTomonty(t1, logn)
	mqPolyMontymulNTT(t1, t2, logn)
	for u := 0; u < n; u++ {
		t2[u] = uint16(mqConvSmall(int32(f[u])))
	}
	mqNTT(t2, logn)
	for u := 0; u < n; u++ {
		if t2[u] == 0 {
			return false
		}
		t1[u] = uint16(mqDiv12289(uint32(t1[u]), uint32(t2[u])))
	}
	mqINTT(t1, logn)
	for u := 0; u < n; u++ {
		w := uint32(t1[u])
		w -= q & ^(-((w - (q >> 1)) >> 31))
		gi := int32(w)
		if gi < -127 || gi > +127 {
			return false
		}
		G[u] = int8(gi)
	}
	return true
}
