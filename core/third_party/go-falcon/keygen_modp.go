package falcon

// Arithmetic modulo small 31-bit primes (2^30 < p < 2^31), and the NTT
// over such primes, transliterated from the reference keygen.c. Values
// use Montgomery representation with R = 2^31 mod p.

// modpSet maps a signed value to [0, p-1].
func modpSet(x int32, p uint32) uint32 {
	w := uint32(x)
	w += p & -(w >> 31)
	return w
}

// modpNorm normalizes a modular integer around 0.
func modpNorm(x, p uint32) int32 {
	return int32(x - (p & (((x - ((p + 1) >> 1)) >> 31) - 1)))
}

// modpNinv31 computes -1/p mod 2^31 (p odd).
func modpNinv31(p uint32) uint32 {
	y := 2 - p
	y *= 2 - p*y
	y *= 2 - p*y
	y *= 2 - p*y
	y *= 2 - p*y
	return 0x7FFFFFFF & -y
}

// modpR computes R = 2^31 mod p.
func modpR(p uint32) uint32 {
	return (uint32(1) << 31) - p
}

func modpAdd(a, b, p uint32) uint32 {
	d := a + b - p
	d += p & -(d >> 31)
	return d
}

func modpSub(a, b, p uint32) uint32 {
	d := a - b
	d += p & -(d >> 31)
	return d
}

// modpMontymul computes a*b/R mod p.
func modpMontymul(a, b, p, p0i uint32) uint32 {
	z := uint64(a) * uint64(b)
	w := ((z * uint64(p0i)) & 0x7FFFFFFF) * uint64(p)
	d := uint32((z+w)>>31) - p
	d += p & -(d >> 31)
	return d
}

// modpR2 computes R2 = 2^62 mod p.
func modpR2(p, p0i uint32) uint32 {
	z := modpR(p)
	z = modpAdd(z, z, p)
	z = modpMontymul(z, z, p, p0i)
	z = modpMontymul(z, z, p, p0i)
	z = modpMontymul(z, z, p, p0i)
	z = modpMontymul(z, z, p, p0i)
	z = modpMontymul(z, z, p, p0i)
	z = (z + (p & -(z & 1))) >> 1
	return z
}

// modpRx computes 2^(31*x) mod p, for x up to 2^11.
func modpRx(x uint32, p, p0i, R2 uint32) uint32 {
	x--
	r := R2
	z := modpR(p)
	for i := 0; (uint32(1) << i) <= x; i++ {
		if (x & (uint32(1) << i)) != 0 {
			z = modpMontymul(z, r, p, p0i)
		}
		r = modpMontymul(r, r, p, p0i)
	}
	return z
}

// modpDiv computes a/b mod p (p prime); returns 0 when b = 0.
func modpDiv(a, b, p, p0i, R uint32) uint32 {
	e := p - 2
	z := R
	for i := 30; i >= 0; i-- {
		z = modpMontymul(z, z, p, p0i)
		z2 := modpMontymul(z, b, p, p0i)
		z ^= (z ^ z2) & -((e >> uint(i)) & 1)
	}
	z = modpMontymul(z, 1, p, p0i)
	return modpMontymul(a, z, p, p0i)
}

// modpMkgm2 builds the NTT tables gm and igm for degree 2^logn, from a
// generator g of order 2048 mod p.
func modpMkgm2(gm, igm []uint32, logn uint, g, p, p0i uint32) {
	n := 1 << logn

	R2 := modpR2(p, p0i)
	g = modpMontymul(g, R2, p, p0i)
	for k := logn; k < 10; k++ {
		g = modpMontymul(g, g, p, p0i)
	}

	ig := modpDiv(R2, g, p, p0i, modpR(p))
	k := 10 - logn
	x1 := modpR(p)
	x2 := x1
	for u := 0; u < n; u++ {
		v := rev10[u<<k]
		gm[v] = x1
		igm[v] = x2
		x1 = modpMontymul(x1, g, p, p0i)
		x2 = modpMontymul(x2, ig, p, p0i)
	}
}

// modpNTT2Ext computes the NTT over a polynomial whose elements are
// spaced 'stride' apart in a.
func modpNTT2Ext(a []uint32, stride int, gm []uint32, logn uint, p, p0i uint32) {
	if logn == 0 {
		return
	}
	n := 1 << logn
	t := n
	for m := 1; m < n; m <<= 1 {
		ht := t >> 1
		for u, v1 := 0, 0; u < m; u, v1 = u+1, v1+t {
			s := gm[m+u]
			r1 := v1 * stride
			r2 := r1 + ht*stride
			for v := 0; v < ht; v, r1, r2 = v+1, r1+stride, r2+stride {
				x := a[r1]
				y := modpMontymul(a[r2], s, p, p0i)
				a[r1] = modpAdd(x, y, p)
				a[r2] = modpSub(x, y, p)
			}
		}
		t = ht
	}
}

// modpINTT2Ext computes the inverse NTT (strided).
func modpINTT2Ext(a []uint32, stride int, igm []uint32, logn uint, p, p0i uint32) {
	if logn == 0 {
		return
	}
	n := 1 << logn
	t := 1
	for m := n; m > 1; m >>= 1 {
		hm := m >> 1
		dt := t << 1
		for u, v1 := 0, 0; u < hm; u, v1 = u+1, v1+dt {
			s := igm[hm+u]
			r1 := v1 * stride
			r2 := r1 + t*stride
			for v := 0; v < t; v, r1, r2 = v+1, r1+stride, r2+stride {
				x := a[r1]
				y := a[r2]
				a[r1] = modpAdd(x, y, p)
				a[r2] = modpMontymul(modpSub(x, y, p), s, p, p0i)
			}
		}
		t = dt
	}

	ni := uint32(1) << (31 - logn)
	for k, r := 0, 0; k < n; k, r = k+1, r+stride {
		a[r] = modpMontymul(a[r], ni, p, p0i)
	}
}

func modpNTT2(a []uint32, gm []uint32, logn uint, p, p0i uint32) {
	modpNTT2Ext(a, 1, gm, logn, p, p0i)
}

func modpINTT2(a []uint32, igm []uint32, logn uint, p, p0i uint32) {
	modpINTT2Ext(a, 1, igm, logn, p, p0i)
}

// modpPolyRecRes computes f' = f0^2 - X*f1^2 (over the first N/2
// elements of f, which is in NTT form): the recursive residue step.
func modpPolyRecRes(f []uint32, logn uint, p, p0i, R2 uint32) {
	hn := 1 << (logn - 1)
	for u := 0; u < hn; u++ {
		w0 := f[(u<<1)+0]
		w1 := f[(u<<1)+1]
		f[u] = modpMontymul(modpMontymul(w0, w1, p, p0i), R2, p, p0i)
	}
}
