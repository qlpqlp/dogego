package falcon

// Reduced big-integer implementation for the NTRU solver,
// transliterated from the reference keygen.c. Big integers are arrays
// of 31-bit words (little-endian, top bit of each uint32 zero);
// negative values use two's complement.

// zintSub subtracts b from a (same length) if ctl = 1; the carry is
// returned either way.
func zintSub(a, b []uint32, length int, ctl uint32) uint32 {
	cc := uint32(0)
	m := -ctl
	for u := 0; u < length; u++ {
		aw := a[u]
		w := aw - b[u] - cc
		cc = w >> 31
		aw ^= ((w & 0x7FFFFFFF) ^ aw) & m
		a[u] = aw
	}
	return cc
}

// zintMulSmall multiplies m (mlen words) by x < 2^31; returns the
// carry word.
func zintMulSmall(m []uint32, mlen int, x uint32) uint32 {
	cc := uint32(0)
	for u := 0; u < mlen; u++ {
		z := uint64(m[u])*uint64(x) + uint64(cc)
		m[u] = uint32(z) & 0x7FFFFFFF
		cc = uint32(z >> 31)
	}
	return cc
}

// zintModSmallUnsigned reduces an unsigned big integer modulo a small
// prime p.
func zintModSmallUnsigned(d []uint32, dlen int, p, p0i, R2 uint32) uint32 {
	x := uint32(0)
	u := dlen
	for u > 0 {
		u--
		x = modpMontymul(x, R2, p, p0i)
		w := d[u] - p
		w += p & -(w >> 31)
		x = modpAdd(x, w, p)
	}
	return x
}

// zintModSmallSigned is like zintModSmallUnsigned for signed values;
// Rx = 2^(31*dlen) mod p.
func zintModSmallSigned(d []uint32, dlen int, p, p0i, R2, Rx uint32) uint32 {
	if dlen == 0 {
		return 0
	}
	z := zintModSmallUnsigned(d, dlen, p, p0i, R2)
	z = modpSub(z, Rx&-(d[dlen-1]>>30), p)
	return z
}

// zintAddMulSmall adds y*s to x; x and y have 'length' words, the new
// x has length+1 words.
func zintAddMulSmall(x, y []uint32, length int, s uint32) {
	cc := uint32(0)
	for u := 0; u < length; u++ {
		xw := x[u]
		yw := y[u]
		z := uint64(yw)*uint64(s) + uint64(xw) + uint64(cc)
		x[u] = uint32(z) & 0x7FFFFFFF
		cc = uint32(z >> 31)
	}
	x[length] = cc
}

// zintNormZero normalizes x around 0 modulo p (subtract p if x > p/2).
func zintNormZero(x, p []uint32, length int) {
	r := uint32(0)
	bb := uint32(0)
	u := length
	for u > 0 {
		u--
		wx := x[u]
		wp := (p[u] >> 1) | (bb << 30)
		bb = p[u] & 1

		cc := wp - wx
		cc = ((-cc) >> 31) | -(cc >> 31)

		r |= cc & ((r & 1) - 1)
	}
	zintSub(x, p, length, r>>31)
}

// zintRebuildCRT rebuilds 'num' integers (xlen words each, spaced
// xstride apart in xx) from their RNS representation modulo the small
// primes. tmp must have xlen words.
func zintRebuildCRT(xx []uint32, xlen, xstride, num int,
	normalizeSigned bool, tmp []uint32) {

	tmp[0] = primes[0].p
	for u := 1; u < xlen; u++ {
		p := primes[u].p
		s := primes[u].s
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)

		for v, x := 0, 0; v < num; v, x = v+1, x+xstride {
			xp := xx[x+u]
			xq := zintModSmallUnsigned(xx[x:], u, p, p0i, R2)
			xr := modpMontymul(s, modpSub(xp, xq, p), p, p0i)
			zintAddMulSmall(xx[x:], tmp, u, xr)
		}

		tmp[u] = zintMulSmall(tmp, u, p)
	}

	if normalizeSigned {
		for u, x := 0, 0; u < num; u, x = u+1, x+xstride {
			zintNormZero(xx[x:], tmp, xlen)
		}
	}
}

// zintNegate negates a if ctl = 1.
func zintNegate(a []uint32, length int, ctl uint32) {
	cc := ctl
	m := -ctl >> 1
	for u := 0; u < length; u++ {
		aw := a[u]
		aw = (aw ^ m) + cc
		a[u] = aw & 0x7FFFFFFF
		cc = aw >> 31
	}
}

// zintCoReduce replaces a with (a*xa+b*xb)/2^31 and b with
// (a*ya+b*yb)/2^31, negating results that come out negative; the
// returned value records the negations (bit 0 for a, bit 1 for b).
func zintCoReduce(a, b []uint32, length int, xa, xb, ya, yb int64) uint32 {
	cca := int64(0)
	ccb := int64(0)
	for u := 0; u < length; u++ {
		wa := a[u]
		wb := b[u]
		za := uint64(wa)*uint64(xa) + uint64(wb)*uint64(xb) + uint64(cca)
		zb := uint64(wa)*uint64(ya) + uint64(wb)*uint64(yb) + uint64(ccb)
		if u > 0 {
			a[u-1] = uint32(za) & 0x7FFFFFFF
			b[u-1] = uint32(zb) & 0x7FFFFFFF
		}
		cca = int64(za) >> 31
		ccb = int64(zb) >> 31
	}
	a[length-1] = uint32(cca)
	b[length-1] = uint32(ccb)

	nega := uint32(uint64(cca) >> 63)
	negb := uint32(uint64(ccb) >> 63)
	zintNegate(a, length, nega)
	zintNegate(b, length, negb)
	return nega | (negb << 1)
}

// zintFinishMod completes a Montgomery-style reduction: if neg = 1
// then -m <= a < 0 and m is added; otherwise 0 <= a < 2m and m is
// conditionally subtracted.
func zintFinishMod(a []uint32, length int, m []uint32, neg uint32) {
	cc := uint32(0)
	for u := 0; u < length; u++ {
		cc = (a[u] - m[u] - cc) >> 31
	}

	xm := -neg >> 1
	ym := -(neg | (1 - cc))
	cc = neg
	for u := 0; u < length; u++ {
		aw := a[u]
		mw := (m[u] ^ xm) & ym
		aw = aw - mw - cc
		a[u] = aw & 0x7FFFFFFF
		cc = aw >> 31
	}
}

// zintCoReduceMod is like zintCoReduce but modulo m (odd); m0i is
// -1/m[0] mod 2^31.
func zintCoReduceMod(a, b, m []uint32, length int, m0i uint32,
	xa, xb, ya, yb int64) {

	cca := int64(0)
	ccb := int64(0)
	fa := ((a[0]*uint32(xa) + b[0]*uint32(xb)) * m0i) & 0x7FFFFFFF
	fb := ((a[0]*uint32(ya) + b[0]*uint32(yb)) * m0i) & 0x7FFFFFFF
	for u := 0; u < length; u++ {
		wa := a[u]
		wb := b[u]
		za := uint64(wa)*uint64(xa) + uint64(wb)*uint64(xb) +
			uint64(m[u])*uint64(fa) + uint64(cca)
		zb := uint64(wa)*uint64(ya) + uint64(wb)*uint64(yb) +
			uint64(m[u])*uint64(fb) + uint64(ccb)
		if u > 0 {
			a[u-1] = uint32(za) & 0x7FFFFFFF
			b[u-1] = uint32(zb) & 0x7FFFFFFF
		}
		cca = int64(za) >> 31
		ccb = int64(zb) >> 31
	}
	a[length-1] = uint32(cca)
	b[length-1] = uint32(ccb)

	zintFinishMod(a, length, m, uint32(uint64(cca)>>63))
	zintFinishMod(b, length, m, uint32(uint64(ccb)>>63))
}

// zintBezout computes (u, v) such that x*u - y*v = 1, via a
// constant-time binary extended GCD. Returns 1 if GCD(x, y) = 1.
// tmp must have 4*length words.
func zintBezout(u, v, x, y []uint32, length int, tmp []uint32) int {
	if length == 0 {
		return 0
	}

	u0 := u
	v0 := v
	u1 := tmp[:length]
	v1 := tmp[length : 2*length]
	a := tmp[2*length : 3*length]
	b := tmp[3*length : 4*length]

	x0i := modpNinv31(x[0])
	y0i := modpNinv31(y[0])

	copy(a, x[:length])
	copy(b, y[:length])
	u0[0] = 1
	for i := 1; i < length; i++ {
		u0[i] = 0
	}
	for i := 0; i < length; i++ {
		v0[i] = 0
	}
	copy(u1, y[:length])
	copy(v1, x[:length])
	v1[0]--

	for num := 62*uint32(length) + 30; num >= 30; num -= 30 {
		// Extract the top words of a and b.
		c0 := uint32(0xFFFFFFFF)
		c1 := uint32(0xFFFFFFFF)
		a0 := uint32(0)
		a1 := uint32(0)
		b0 := uint32(0)
		b1 := uint32(0)
		j := length
		for j > 0 {
			j--
			aw := a[j]
			bw := b[j]
			a0 ^= (a0 ^ aw) & c0
			a1 ^= (a1 ^ aw) & c1
			b0 ^= (b0 ^ bw) & c0
			b1 ^= (b1 ^ bw) & c1
			c1 = c0
			c0 &= (((aw | bw) + 0x7FFFFFFF) >> 31) - 1
		}

		a1 |= a0 & c1
		a0 &= ^c1
		b1 |= b0 & c1
		b0 &= ^c1
		aHi := (uint64(a0) << 31) + uint64(a1)
		bHi := (uint64(b0) << 31) + uint64(b1)
		aLo := a[0]
		bLo := b[0]

		// Compute the reduction factors.
		pa := int64(1)
		pb := int64(0)
		qa := int64(0)
		qb := int64(1)
		for i := uint(0); i < 31; i++ {
			rz := bHi - aHi
			rt := uint32((rz ^ ((aHi ^ bHi) & (aHi ^ rz))) >> 63)

			oa := (aLo >> i) & 1
			ob := (bLo >> i) & 1
			cAB := oa & ob & rt
			cBA := oa & ob & ^rt & 1
			cA := cAB | (oa ^ 1)

			aLo -= bLo & -cAB
			aHi -= bHi & -uint64(cAB)
			pa -= qa & -int64(cAB)
			pb -= qb & -int64(cAB)
			bLo -= aLo & -cBA
			bHi -= aHi & -uint64(cBA)
			qa -= pa & -int64(cBA)
			qb -= pb & -int64(cBA)

			aLo += aLo & (cA - 1)
			pa += pa & (int64(cA) - 1)
			pb += pb & (int64(cA) - 1)
			aHi ^= (aHi ^ (aHi >> 1)) & -uint64(cA)
			bLo += bLo & -cA
			qa += qa & -int64(cA)
			qb += qb & -int64(cA)
			bHi ^= (bHi ^ (bHi >> 1)) & (uint64(cA) - 1)
		}

		r := zintCoReduce(a, b, length, pa, pb, qa, qb)
		pa -= (pa + pa) & -int64(r&1)
		pb -= (pb + pb) & -int64(r&1)
		qa -= (qa + qa) & -int64(r>>1)
		qb -= (qb + qb) & -int64(r>>1)
		zintCoReduceMod(u0, u1, y, length, y0i, pa, pb, qa, qb)
		zintCoReduceMod(v0, v1, x, length, x0i, pa, pb, qa, qb)
	}

	rc := a[0] ^ 1
	for j := 1; j < length; j++ {
		rc |= a[j]
	}
	return int((1 - ((rc | -rc) >> 31)) & x[0] & y[0])
}

// zintAddScaledMulSmall adds k*y*2^sc to x (signed values); sc is
// given as sch = sc/31 and scl = sc%31. xlen >= ylen.
func zintAddScaledMulSmall(x []uint32, xlen int, y []uint32, ylen int,
	k int32, sch, scl uint32) {

	if ylen == 0 {
		return
	}

	ysign := -(y[ylen-1] >> 30) >> 1
	tw := uint32(0)
	cc := int32(0)
	for u := int(sch); u < xlen; u++ {
		v := u - int(sch)
		var wy uint32
		if v < ylen {
			wy = y[v]
		} else {
			wy = ysign
		}
		wys := ((wy << scl) & 0x7FFFFFFF) | tw
		tw = wy >> (31 - scl)

		z := uint64(int64(wys)*int64(k) + int64(x[u]) + int64(cc))
		x[u] = uint32(z) & 0x7FFFFFFF
		cc = int32(uint32(z >> 31))
	}
}

// zintSubScaled subtracts y*2^sc from x (signed values).
func zintSubScaled(x []uint32, xlen int, y []uint32, ylen int, sch, scl uint32) {
	if ylen == 0 {
		return
	}

	ysign := -(y[ylen-1] >> 30) >> 1
	tw := uint32(0)
	cc := uint32(0)
	for u := int(sch); u < xlen; u++ {
		v := u - int(sch)
		var wy uint32
		if v < ylen {
			wy = y[v]
		} else {
			wy = ysign
		}
		wys := ((wy << scl) & 0x7FFFFFFF) | tw
		tw = wy >> (31 - scl)

		w := x[u] - wys - cc
		x[u] = w & 0x7FFFFFFF
		cc = w >> 31
	}
}

// zintOneToPlain converts a one-word signed big integer to an int32.
func zintOneToPlain(x uint32) int32 {
	w := x
	w |= (w & 0x40000000) << 1
	return int32(w)
}
