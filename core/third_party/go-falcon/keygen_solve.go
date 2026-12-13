package falcon

// NTRU equation solver, transliterated from the reference keygen.c.
// Given the sampled f and g, computes F and G such that
// f*G - g*F = q mod (X^N + 1).

// depthIntFG is the deepest recursion depth at which k*f is computed
// with the NTT rather than the quadratic algorithm.
const depthIntFG = 4

// polyBigToFp converts a polynomial of big-integer coefficients to
// floating point. Each coefficient window is flen words starting at
// off + u*fstride; the sign is taken from the window's top word.
func polyBigToFp(d []fpr, f []uint32, off, flen, fstride int, logn uint) {
	n := 1 << logn
	if flen == 0 {
		for u := 0; u < n; u++ {
			d[u] = fprZero
		}
		return
	}
	for u := 0; u < n; u++ {
		base := off + u*fstride
		neg := -(f[base+flen-1] >> 30)
		xm := neg >> 1
		cc := neg & 1
		x := fprZero
		fsc := fprOne
		for v := 0; v < flen; v++ {
			w := (f[base+v] ^ xm) + cc
			cc = w >> 31
			w &= 0x7FFFFFFF
			w -= (w << 1) & neg
			x = fprAdd(x, fprMul(fprOf(int64(int32(w))), fsc))
			fsc = fprMul(fsc, fprPtwo31)
		}
		d[u] = x
	}
}

// polyBigToSmall converts one-word signed coefficients to int8,
// rejecting values beyond lim.
func polyBigToSmall(d []int8, s []uint32, lim int32, logn uint) bool {
	n := 1 << logn
	for u := 0; u < n; u++ {
		z := zintOneToPlain(s[u])
		if z < -lim || z > lim {
			return false
		}
		d[u] = int8(z)
	}
	return true
}

// polySubScaled subtracts k*f (scaled by 2^sc) from F, using the
// quadratic algorithm. Rows of F are Fstride words apart; rows of f
// are fstride apart.
func polySubScaled(F []uint32, Flen, Fstride int,
	f []uint32, flen, fstride int,
	k []int32, sch, scl uint32, logn uint) {

	n := 1 << logn
	for u := 0; u < n; u++ {
		kf := -k[u]
		xo := u * Fstride
		yo := 0
		for v := 0; v < n; v++ {
			zintAddScaledMulSmall(F[xo:], Flen, f[yo:], flen, kf, sch, scl)
			if u+v == n-1 {
				xo = 0
				kf = -kf
			} else {
				xo += Fstride
			}
			yo += fstride
		}
	}
}

// polySubScaledNtt is polySubScaled with k*f computed via the NTT
// (used at low depth, where the degree is large).
func polySubScaledNtt(F []uint32, Flen, Fstride int,
	f []uint32, flen, fstride int,
	k []int32, sch, scl uint32, logn uint) {

	n := 1 << logn
	tlen := flen + 1
	// Called once per Babai iteration, so these are wiped locally
	// rather than accumulated in the solver workspace.
	gm := make([]uint32, n)
	igm := make([]uint32, n)
	fk := make([]uint32, n*tlen)
	t1 := make([]uint32, n)
	defer wipe(gm)
	defer wipe(igm)
	defer wipe(fk)
	defer wipe(t1)

	// Compute k*f in fk, in RNS notation.
	for u := 0; u < tlen; u++ {
		p := primes[u].p
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)
		Rx := modpRx(uint32(flen), p, p0i, R2)
		modpMkgm2(gm, igm, logn, primes[u].g, p, p0i)

		for v := 0; v < n; v++ {
			t1[v] = modpSet(k[v], p)
		}
		modpNTT2(t1, gm, logn, p, p0i)
		for v, yo, xo := 0, 0, u; v < n; v, yo, xo = v+1, yo+fstride, xo+tlen {
			fk[xo] = zintModSmallSigned(f[yo:], flen, p, p0i, R2, Rx)
		}
		modpNTT2Ext(fk[u:], tlen, gm, logn, p, p0i)
		for v, xo := 0, u; v < n; v, xo = v+1, xo+tlen {
			fk[xo] = modpMontymul(
				modpMontymul(t1[v], fk[xo], p, p0i), R2, p, p0i)
		}
		modpINTT2Ext(fk[u:], tlen, igm, logn, p, p0i)
	}

	// Rebuild k*f.
	zintRebuildCRT(fk, tlen, tlen, n, true, t1)

	// Subtract k*f, scaled, from F.
	for u, xo, yo := 0, 0, 0; u < n; u, xo, yo = u+1, xo+Fstride, yo+tlen {
		zintSubScaled(F[xo:], Flen, fk[yo:], tlen, sch, scl)
	}
}

// makeFgStep computes f' and g' of degree N/2 (length for depth+1)
// from f and g of degree N (length for depth), all inside data
// (layout identical to the C code). Values are in RNS; input and/or
// output may also be in NTT form.
func makeFgStep(data []uint32, logn uint, depth uint, inNtt, outNtt bool) {
	n := 1 << logn
	hn := n >> 1
	slen := maxBlSmall[depth]
	tlen := maxBlSmall[depth+1]

	// Layout: fd gd fs gs gm igm t1
	fd := data
	gd := data[hn*tlen:]
	fs := data[2*hn*tlen:]
	gs := data[2*hn*tlen+n*slen:]
	gm := data[2*hn*tlen+2*n*slen:]
	igm := data[2*hn*tlen+2*n*slen+n:]
	t1 := data[2*hn*tlen+2*n*slen+2*n:]
	copy(fs[:2*n*slen], data[:2*n*slen])

	// First slen words: use the input values directly, applying
	// inverse NTT as we go.
	for u := 0; u < slen; u++ {
		p := primes[u].p
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)
		modpMkgm2(gm, igm, logn, primes[u].g, p, p0i)

		for v, xo := 0, u; v < n; v, xo = v+1, xo+slen {
			t1[v] = fs[xo]
		}
		if !inNtt {
			modpNTT2(t1, gm, logn, p, p0i)
		}
		for v, xo := 0, u; v < hn; v, xo = v+1, xo+tlen {
			w0 := t1[(v<<1)+0]
			w1 := t1[(v<<1)+1]
			fd[xo] = modpMontymul(
				modpMontymul(w0, w1, p, p0i), R2, p, p0i)
		}
		if inNtt {
			modpINTT2Ext(fs[u:], slen, igm, logn, p, p0i)
		}

		for v, xo := 0, u; v < n; v, xo = v+1, xo+slen {
			t1[v] = gs[xo]
		}
		if !inNtt {
			modpNTT2(t1, gm, logn, p, p0i)
		}
		for v, xo := 0, u; v < hn; v, xo = v+1, xo+tlen {
			w0 := t1[(v<<1)+0]
			w1 := t1[(v<<1)+1]
			gd[xo] = modpMontymul(
				modpMontymul(w0, w1, p, p0i), R2, p, p0i)
		}
		if inNtt {
			modpINTT2Ext(gs[u:], slen, igm, logn, p, p0i)
		}

		if !outNtt {
			modpINTT2Ext(fd[u:], tlen, igm, logn-1, p, p0i)
			modpINTT2Ext(gd[u:], tlen, igm, logn-1, p, p0i)
		}
	}

	// The fs and gs words have been de-NTTized; rebuild the values.
	zintRebuildCRT(fs, slen, slen, n, true, gm)
	zintRebuildCRT(gs, slen, slen, n, true, gm)

	// Remaining words: modular reductions to extract the values.
	for u := slen; u < tlen; u++ {
		p := primes[u].p
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)
		Rx := modpRx(uint32(slen), p, p0i, R2)
		modpMkgm2(gm, igm, logn, primes[u].g, p, p0i)
		for v, xo := 0, 0; v < n; v, xo = v+1, xo+slen {
			t1[v] = zintModSmallSigned(fs[xo:], slen, p, p0i, R2, Rx)
		}
		modpNTT2(t1, gm, logn, p, p0i)
		for v, xo := 0, u; v < hn; v, xo = v+1, xo+tlen {
			w0 := t1[(v<<1)+0]
			w1 := t1[(v<<1)+1]
			fd[xo] = modpMontymul(
				modpMontymul(w0, w1, p, p0i), R2, p, p0i)
		}
		for v, xo := 0, 0; v < n; v, xo = v+1, xo+slen {
			t1[v] = zintModSmallSigned(gs[xo:], slen, p, p0i, R2, Rx)
		}
		modpNTT2(t1, gm, logn, p, p0i)
		for v, xo := 0, u; v < hn; v, xo = v+1, xo+tlen {
			w0 := t1[(v<<1)+0]
			w1 := t1[(v<<1)+1]
			gd[xo] = modpMontymul(
				modpMontymul(w0, w1, p, p0i), R2, p, p0i)
		}

		if !outNtt {
			modpINTT2Ext(fd[u:], tlen, igm, logn-1, p, p0i)
			modpINTT2Ext(gd[u:], tlen, igm, logn-1, p, p0i)
		}
	}
}

// makeFg computes f and g at the given depth, in RNS notation
// (optionally NTT). The returned buffer holds ft then gt, each
// n_d * slen words with n_d = 2^(logn-depth) and slen for that depth.
func makeFg(ws *ntruScratch, f, g []int8, logn uint, depth uint, outNtt bool) []uint32 {
	n := 1 << logn

	// Buffer sized for the largest intermediate step layout.
	size := 2 * n
	if depth == 0 && outNtt {
		size = 4 * n
	}
	for d := uint(0); d < depth; d++ {
		nd := 1 << (logn - d)
		// The 3*nd covers gm/igm/t1; the extra maxBlSmall[d] covers
		// the CRT rebuild scratch, which starts at gm and may exceed
		// 3*nd at deep levels (the C code spills into the same flat
		// buffer).
		need := 2*(nd>>1)*maxBlSmall[d+1] + 2*nd*maxBlSmall[d] +
			3*nd + maxBlSmall[d]
		if need > size {
			size = need
		}
	}
	data := ws.mkU32(size)

	ft := data
	gt := data[n:]
	p0 := primes[0].p
	for u := 0; u < n; u++ {
		ft[u] = modpSet(int32(f[u]), p0)
		gt[u] = modpSet(int32(g[u]), p0)
	}

	if depth == 0 && outNtt {
		p := primes[0].p
		p0i := modpNinv31(p)
		gm := data[2*n:]
		igm := data[3*n:]
		modpMkgm2(gm, igm, logn, primes[0].g, p, p0i)
		modpNTT2(ft, gm, logn, p, p0i)
		modpNTT2(gt, gm, logn, p, p0i)
		return data
	}

	for d := uint(0); d < depth; d++ {
		makeFgStep(data, logn-d, d, d != 0, (d+1) < depth || outNtt)
	}
	return data
}

// solveNTRUDeepest computes the resultants of f and g with X^N+1 and
// applies the binary GCD; returns [F | G], each 'len' words, or nil.
func solveNTRUDeepest(ws *ntruScratch, lognTop uint, f, g []int8) []uint32 {
	length := maxBlSmall[lognTop]

	data := makeFg(ws, f, g, lognTop, lognTop, false)
	fp := ws.mkU32(length)
	gp := ws.mkU32(length)
	copy(fp, data[:length])
	copy(gp, data[length:2*length])

	t1 := ws.mkU32(length)
	zintRebuildCRT(fp, length, length, 1, false, t1)
	zintRebuildCRT(gp, length, length, 1, false, t1)

	Fp := ws.mkU32(length)
	Gp := ws.mkU32(length)
	tmp := ws.mkU32(4 * length)
	// fp*Gp - gp*Fp = 1
	if zintBezout(Gp, Fp, fp, gp, length, tmp) == 0 {
		return nil
	}

	if zintMulSmall(Fp, length, q) != 0 || zintMulSmall(Gp, length, q) != 0 {
		return nil
	}

	out := ws.mkU32(2 * length)
	copy(out[:length], Fp)
	copy(out[length:], Gp)
	return out
}

// solveNTRUIntermediate lifts the deeper level's [Fd | Gd] (hn values
// of dlen words each) to this depth's [F | G] (n values of slen words
// each), with Babai reduction. Returns nil on failure.
func solveNTRUIntermediate(ws *ntruScratch, lognTop uint, f, g []int8, depth uint, FGin []uint32) []uint32 {
	logn := lognTop - depth
	n := 1 << logn
	hn := n >> 1

	slen := maxBlSmall[depth]
	dlen := maxBlSmall[depth+1]
	llen := maxBlLarge[depth]

	Fd := FGin
	Gd := FGin[dlen*hn:]

	// Input f and g for this level, in RNS + NTT.
	data := makeFg(ws, f, g, lognTop, depth, true)
	ft := ws.mkU32(n * slen)
	gt := ws.mkU32(n * slen)
	copy(ft, data[:n*slen])
	copy(gt, data[n*slen:2*n*slen])

	// Reduce Fd and Gd modulo all the primes we need, into the
	// columns of Ft and Gt (hn values in each).
	Ft := ws.mkU32(n * llen)
	Gt := ws.mkU32(n * llen)
	for u := 0; u < llen; u++ {
		p := primes[u].p
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)
		Rx := modpRx(uint32(dlen), p, p0i, R2)
		for v, xs, xd := 0, 0, u; v < hn; v, xs, xd = v+1, xs+dlen, xd+llen {
			Ft[xd] = zintModSmallSigned(Fd[xs:], dlen, p, p0i, R2, Rx)
			Gt[xd] = zintModSmallSigned(Gd[xs:], dlen, p, p0i, R2, Rx)
		}
	}

	// Compute F and G modulo sufficiently many small primes.
	gm := ws.mkU32(n)
	igm := ws.mkU32(n)
	fx := ws.mkU32(n)
	gx := ws.mkU32(n)
	Fp := ws.mkU32(hn)
	Gp := ws.mkU32(hn)
	t1 := ws.mkU32(max(slen, llen))
	for u := 0; u < llen; u++ {
		p := primes[u].p
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)

		// Once slen words are processed, f and g have been
		// de-NTTized and can be rebuilt.
		if u == slen {
			zintRebuildCRT(ft, slen, slen, n, true, t1)
			zintRebuildCRT(gt, slen, slen, n, true, t1)
		}

		modpMkgm2(gm, igm, logn, primes[u].g, p, p0i)

		if u < slen {
			for v, xo := 0, u; v < n; v, xo = v+1, xo+slen {
				fx[v] = ft[xo]
				gx[v] = gt[xo]
			}
			modpINTT2Ext(ft[u:], slen, igm, logn, p, p0i)
			modpINTT2Ext(gt[u:], slen, igm, logn, p, p0i)
		} else {
			Rx := modpRx(uint32(slen), p, p0i, R2)
			for v, xo := 0, 0; v < n; v, xo = v+1, xo+slen {
				fx[v] = zintModSmallSigned(ft[xo:], slen, p, p0i, R2, Rx)
				gx[v] = zintModSmallSigned(gt[xo:], slen, p, p0i, R2, Rx)
			}
			modpNTT2(fx, gm, logn, p, p0i)
			modpNTT2(gx, gm, logn, p, p0i)
		}

		// F' and G' modulo p, in NTT form (degree n/2).
		for v, xo := 0, u; v < hn; v, xo = v+1, xo+llen {
			Fp[v] = Ft[xo]
			Gp[v] = Gt[xo]
		}
		modpNTT2(Fp, gm, logn-1, p, p0i)
		modpNTT2(Gp, gm, logn-1, p, p0i)

		// F = F'(x^2)*adj(g), G = G'(x^2)*adj(f), computed in NTT
		// (roots of a pair are consecutive in bit-reversal order).
		for v, xo := 0, u; v < hn; v, xo = v+1, xo+(llen<<1) {
			ftA := fx[(v<<1)+0]
			ftB := fx[(v<<1)+1]
			gtA := gx[(v<<1)+0]
			gtB := gx[(v<<1)+1]
			mFp := modpMontymul(Fp[v], R2, p, p0i)
			mGp := modpMontymul(Gp[v], R2, p, p0i)
			Ft[xo] = modpMontymul(gtB, mFp, p, p0i)
			Ft[xo+llen] = modpMontymul(gtA, mFp, p, p0i)
			Gt[xo] = modpMontymul(ftB, mGp, p, p0i)
			Gt[xo+llen] = modpMontymul(ftA, mGp, p, p0i)
		}
		modpINTT2Ext(Ft[u:], llen, igm, logn, p, p0i)
		modpINTT2Ext(Gt[u:], llen, igm, logn, p, p0i)
	}

	// Rebuild F and G with the CRT.
	tl := ws.mkU32(llen)
	zintRebuildCRT(Ft, llen, llen, n, true, tl)
	zintRebuildCRT(Gt, llen, llen, n, true, tl)

	// Babai reduction: repeatedly compute
	// k = round((F*adj(f)+G*adj(g)) / (f*adj(f)+g*adj(g))) at a
	// decreasing scale, and subtract k*f from F and k*g from G.
	rt1 := ws.mkFpr(n)
	rt2 := ws.mkFpr(n)
	rt3 := ws.mkFpr(n)
	rt4 := ws.mkFpr(n)
	rt5 := ws.mkFpr(hn)
	k := ws.mkI32(n)

	rlen := slen
	if rlen > 10 {
		rlen = 10
	}
	polyBigToFp(rt3, ft, slen-rlen, rlen, slen, logn)
	polyBigToFp(rt4, gt, slen-rlen, rlen, slen, logn)

	scaleFg := 31 * (slen - rlen)

	minblFg := bitlength[depth].avg - 6*bitlength[depth].std
	maxblFg := bitlength[depth].avg + 6*bitlength[depth].std

	fft(rt3, logn)
	fft(rt4, logn)
	polyInvnorm2FFT(rt5, rt3, rt4, logn)
	polyAdjFFT(rt3, logn)
	polyAdjFFT(rt4, logn)

	FGlen := llen
	maxblFG := 31 * llen

	scaleK := maxblFG - minblFg

	for {
		rlen = FGlen
		if rlen > 10 {
			rlen = 10
		}
		scaleFG := 31 * (FGlen - rlen)
		polyBigToFp(rt1, Ft, FGlen-rlen, rlen, llen, logn)
		polyBigToFp(rt2, Gt, FGlen-rlen, rlen, llen, logn)

		fft(rt1, logn)
		fft(rt2, logn)
		polyMulFFT(rt1, rt3, logn)
		polyMulFFT(rt2, rt4, logn)
		polyAdd(rt2, rt1, logn)
		polyMulAutoadjFFT(rt2, rt5, logn)
		ifft(rt2, logn)

		// Scale correction 2^(-dc) with dc = scale_k - scale_FG +
		// scale_fg, computed by squarings (dc is not secret).
		dc := scaleK - scaleFG + scaleFg
		var pt fpr
		if dc < 0 {
			dc = -dc
			pt = fprTwo
		} else {
			pt = fprOneHalf
		}
		pdc := fprOne
		for dc != 0 {
			if (dc & 1) != 0 {
				pdc = fprMul(pdc, pt)
			}
			dc >>= 1
			pt = fprSqr(pt)
		}

		for u := 0; u < n; u++ {
			xv := fprMul(rt2[u], pdc)

			// Out-of-bounds values mean the reduction failed;
			// the current (f, g) is discarded.
			if fprLt(fprMtwo31m1, xv) == 0 || fprLt(xv, fprPtwo31m1) == 0 {
				return nil
			}
			k[u] = int32(fprRint(xv))
		}

		sch := uint32(scaleK / 31)
		scl := uint32(scaleK % 31)
		if depth <= depthIntFG {
			polySubScaledNtt(Ft, FGlen, llen, ft, slen, slen,
				k, sch, scl, logn)
			polySubScaledNtt(Gt, FGlen, llen, gt, slen, slen,
				k, sch, scl, logn)
		} else {
			polySubScaled(Ft, FGlen, llen, ft, slen, slen,
				k, sch, scl, logn)
			polySubScaled(Gt, FGlen, llen, gt, slen, slen,
				k, sch, scl, logn)
		}

		newMaxblFG := scaleK + maxblFg + 10
		if newMaxblFG < maxblFG {
			maxblFG = newMaxblFG
			if FGlen*31 >= maxblFG+31 {
				FGlen--
			}
		}

		if scaleK <= 0 {
			break
		}
		scaleK -= 25
		if scaleK < 0 {
			scaleK = 0
		}
	}

	// Re-extend the sign if the length dropped below slen.
	if FGlen < slen {
		for u, o := 0, 0; u < n; u, o = u+1, o+llen {
			sw := -(Ft[o+FGlen-1] >> 30) >> 1
			for v := FGlen; v < slen; v++ {
				Ft[o+v] = sw
			}
			sw = -(Gt[o+FGlen-1] >> 30) >> 1
			for v := FGlen; v < slen; v++ {
				Gt[o+v] = sw
			}
		}
	}

	// Compress to slen words per value: [F | G].
	out := ws.mkU32(2 * n * slen)
	for v := 0; v < n; v++ {
		copy(out[v*slen:(v+1)*slen], Ft[v*llen:v*llen+slen])
		copy(out[(n+v)*slen:(n+v+1)*slen], Gt[v*llen:v*llen+slen])
	}
	return out
}

// solveNTRUBinaryDepth1 handles depth 1 with the simplified Babai
// reduction (values fit in 53 bits, single pass). Returns [F | G] at
// one word per coefficient, or nil.
func solveNTRUBinaryDepth1(ws *ntruScratch, lognTop uint, f, g []int8, FGin []uint32) []uint32 {
	const depth = 1
	nTop := 1 << lognTop
	logn := lognTop - depth
	n := 1 << logn
	hn := n >> 1

	slen := maxBlSmall[depth]
	dlen := maxBlSmall[depth+1]
	llen := maxBlLarge[depth]

	Fd := FGin
	Gd := FGin[dlen*hn:]

	// Reduce Fd and Gd modulo the needed primes, into the columns of
	// Ft and Gt.
	Ft := ws.mkU32(n * llen)
	Gt := ws.mkU32(n * llen)
	for u := 0; u < llen; u++ {
		p := primes[u].p
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)
		Rx := modpRx(uint32(dlen), p, p0i, R2)
		for v, xs, xd := 0, 0, u; v < hn; v, xs, xd = v+1, xs+dlen, xd+llen {
			Ft[xd] = zintModSmallSigned(Fd[xs:], dlen, p, p0i, R2, Rx)
			Gt[xd] = zintModSmallSigned(Gd[xs:], dlen, p, p0i, R2, Rx)
		}
	}

	ft := ws.mkU32(n * slen)
	gt := ws.mkU32(n * slen)

	// Compute F and G modulo sufficiently many small primes; f and g
	// at this depth are recomputed from the top-level values via the
	// recursive residue.
	gmTop := ws.mkU32(nTop)
	igmTop := ws.mkU32(nTop)
	fx := ws.mkU32(nTop)
	gx := ws.mkU32(nTop)
	Fp := ws.mkU32(hn)
	Gp := ws.mkU32(hn)
	for u := 0; u < llen; u++ {
		p := primes[u].p
		p0i := modpNinv31(p)
		R2 := modpR2(p, p0i)

		modpMkgm2(gmTop, igmTop, lognTop, primes[u].g, p, p0i)

		for v := 0; v < nTop; v++ {
			fx[v] = modpSet(int32(f[v]), p)
			gx[v] = modpSet(int32(g[v]), p)
		}

		modpNTT2(fx, gmTop, lognTop, p, p0i)
		modpNTT2(gx, gmTop, lognTop, p, p0i)
		for e := lognTop; e > logn; e-- {
			modpPolyRecRes(fx, e, p, p0i, R2)
			modpPolyRecRes(gx, e, p, p0i, R2)
		}

		// A gm/igm table for a larger degree is a valid table for
		// any smaller degree (its prefix), so gmTop/igmTop are used
		// directly below.

		for v, xo := 0, u; v < hn; v, xo = v+1, xo+llen {
			Fp[v] = Ft[xo]
			Gp[v] = Gt[xo]
		}
		modpNTT2(Fp, gmTop, logn-1, p, p0i)
		modpNTT2(Gp, gmTop, logn-1, p, p0i)

		for v, xo := 0, u; v < hn; v, xo = v+1, xo+(llen<<1) {
			ftA := fx[(v<<1)+0]
			ftB := fx[(v<<1)+1]
			gtA := gx[(v<<1)+0]
			gtB := gx[(v<<1)+1]
			mFp := modpMontymul(Fp[v], R2, p, p0i)
			mGp := modpMontymul(Gp[v], R2, p, p0i)
			Ft[xo] = modpMontymul(gtB, mFp, p, p0i)
			Ft[xo+llen] = modpMontymul(gtA, mFp, p, p0i)
			Gt[xo] = modpMontymul(ftB, mGp, p, p0i)
			Gt[xo+llen] = modpMontymul(ftA, mGp, p, p0i)
		}
		modpINTT2Ext(Ft[u:], llen, igmTop, logn, p, p0i)
		modpINTT2Ext(Gt[u:], llen, igmTop, logn, p, p0i)

		// Save ft and gt (only up to slen words).
		if u < slen {
			modpINTT2(fx[:n], igmTop, logn, p, p0i)
			modpINTT2(gx[:n], igmTop, logn, p, p0i)
			for v, xo := 0, u; v < n; v, xo = v+1, xo+slen {
				ft[xo] = fx[v]
				gt[xo] = gx[v]
			}
		}
	}

	// Rebuild f, g, F and G with the CRT.
	tl := ws.mkU32(llen)
	zintRebuildCRT(Ft, llen, llen, n, true, tl)
	zintRebuildCRT(Gt, llen, llen, n, true, tl)
	zintRebuildCRT(ft, slen, slen, n, true, tl)
	zintRebuildCRT(gt, slen, slen, n, true, tl)

	// Babai reduction, one pass, in floating point.
	rt1 := ws.mkFpr(n)
	rt2 := ws.mkFpr(n)
	rt3 := ws.mkFpr(n)
	rt4 := ws.mkFpr(n)
	rt5 := ws.mkFpr(n)
	rt6 := ws.mkFpr(hn)
	polyBigToFp(rt1, Ft, 0, llen, llen, logn)
	polyBigToFp(rt2, Gt, 0, llen, llen, logn)
	polyBigToFp(rt3, ft, 0, slen, slen, logn)
	polyBigToFp(rt4, gt, 0, slen, slen, logn)

	fft(rt1, logn)
	fft(rt2, logn)
	fft(rt3, logn)
	fft(rt4, logn)

	polyAddMuladjFFT(rt5, rt1, rt2, rt3, rt4, logn)
	polyInvnorm2FFT(rt6, rt3, rt4, logn)

	polyMulAutoadjFFT(rt5, rt6, logn)

	ifft(rt5, logn)
	for u := 0; u < n; u++ {
		z := rt5[u]
		if fprLt(z, fprPtwo63m1) == 0 || fprLt(fprMtwo63m1, z) == 0 {
			return nil
		}
		rt5[u] = fprOf(fprRint(z))
	}
	fft(rt5, logn)

	polyMulFFT(rt3, rt5, logn)
	polyMulFFT(rt4, rt5, logn)
	polySub(rt1, rt3, logn)
	polySub(rt2, rt4, logn)
	ifft(rt1, logn)
	ifft(rt2, logn)

	out := ws.mkU32(2 * n)
	for u := 0; u < n; u++ {
		out[u] = uint32(fprRint(rt1[u]))
		out[n+u] = uint32(fprRint(rt2[u]))
	}
	return out
}

// solveNTRUBinaryDepth0 handles the top level (depth 0); everything
// fits in one small prime. Returns [F | G] at one word per
// coefficient (signed, two's complement), or nil.
func solveNTRUBinaryDepth0(ws *ntruScratch, logn uint, f, g []int8, FGin []uint32) []uint32 {
	n := 1 << logn
	hn := n >> 1

	p := primes[0].p
	p0i := modpNinv31(p)
	R2 := modpR2(p, p0i)

	gm := ws.mkU32(n)
	igm := ws.mkU32(n)
	modpMkgm2(gm, igm, logn, primes[0].g, p, p0i)

	// F' and G' (degree n/2) in NTT representation.
	Fp := ws.mkU32(hn)
	Gp := ws.mkU32(hn)
	for u := 0; u < hn; u++ {
		Fp[u] = modpSet(zintOneToPlain(FGin[u]), p)
		Gp[u] = modpSet(zintOneToPlain(FGin[hn+u]), p)
	}
	modpNTT2(Fp, gm, logn-1, p, p0i)
	modpNTT2(Gp, gm, logn-1, p, p0i)

	// f and g in NTT representation.
	ft := ws.mkU32(n)
	gt := ws.mkU32(n)
	for u := 0; u < n; u++ {
		ft[u] = modpSet(int32(f[u]), p)
		gt[u] = modpSet(int32(g[u]), p)
	}
	modpNTT2(ft, gm, logn, p, p0i)
	modpNTT2(gt, gm, logn, p, p0i)

	// Unreduced F and G, built in ft and gt.
	for u := 0; u < n; u += 2 {
		ftA := ft[u+0]
		ftB := ft[u+1]
		gtA := gt[u+0]
		gtB := gt[u+1]
		mFp := modpMontymul(Fp[u>>1], R2, p, p0i)
		mGp := modpMontymul(Gp[u>>1], R2, p, p0i)
		ft[u+0] = modpMontymul(gtB, mFp, p, p0i)
		ft[u+1] = modpMontymul(gtA, mFp, p, p0i)
		gt[u+0] = modpMontymul(ftB, mGp, p, p0i)
		gt[u+1] = modpMontymul(ftA, mGp, p, p0i)
	}
	modpINTT2(ft, igm, logn, p, p0i)
	modpINTT2(gt, igm, logn, p, p0i)

	// FF and GG hold F and G; convert them to NTT.
	FF := ws.mkU32(n)
	GG := ws.mkU32(n)
	copy(FF, ft)
	copy(GG, gt)
	modpNTT2(FF, gm, logn, p, p0i)
	modpNTT2(GG, gm, logn, p, p0i)

	// t2 = F*adj(f) + G*adj(g), t3 = f*adj(f) + g*adj(g), via NTT.
	t2 := ws.mkU32(n)
	t3 := ws.mkU32(n)
	t4 := ws.mkU32(n)
	t5 := ws.mkU32(n)

	t4[0] = modpSet(int32(f[0]), p)
	t5[0] = t4[0]
	for u := 1; u < n; u++ {
		t4[u] = modpSet(int32(f[u]), p)
		t5[n-u] = modpSet(int32(-int32(f[u])), p)
	}
	modpNTT2(t4, gm, logn, p, p0i)
	modpNTT2(t5, gm, logn, p, p0i)
	for u := 0; u < n; u++ {
		w := modpMontymul(t5[u], R2, p, p0i)
		t2[u] = modpMontymul(w, FF[u], p, p0i)
		t3[u] = modpMontymul(w, t4[u], p, p0i)
	}

	t4[0] = modpSet(int32(g[0]), p)
	t5[0] = t4[0]
	for u := 1; u < n; u++ {
		t4[u] = modpSet(int32(g[u]), p)
		t5[n-u] = modpSet(int32(-int32(g[u])), p)
	}
	modpNTT2(t4, gm, logn, p, p0i)
	modpNTT2(t5, gm, logn, p, p0i)
	for u := 0; u < n; u++ {
		w := modpMontymul(t5[u], R2, p, p0i)
		t2[u] = modpAdd(t2[u], modpMontymul(w, GG[u], p, p0i), p)
		t3[u] = modpAdd(t3[u], modpMontymul(w, t4[u], p, p0i), p)
	}

	// Back to normal representation, normalized around 0.
	modpINTT2(t2, igm, logn, p, p0i)
	modpINTT2(t3, igm, logn, p, p0i)
	num := ws.mkU32(n)
	den := ws.mkU32(n)
	for u := 0; u < n; u++ {
		num[u] = uint32(modpNorm(t2[u], p))
		den[u] = uint32(modpNorm(t3[u], p))
	}

	// k = round((F*adj(f)+G*adj(g)) / (f*adj(f)+g*adj(g))), via FFT
	// (the divisor is auto-adjoint, so its FFT form is real).
	rt3 := ws.mkFpr(n)
	for u := 0; u < n; u++ {
		rt3[u] = fprOf(int64(int32(den[u])))
	}
	fft(rt3, logn)
	rt2 := ws.mkFpr(hn)
	copy(rt2, rt3[:hn])

	rt1 := ws.mkFpr(n)
	for u := 0; u < n; u++ {
		rt1[u] = fprOf(int64(int32(num[u])))
	}
	fft(rt1, logn)

	polyDivAutoadjFFT(rt1, rt2, logn)
	ifft(rt1, logn)
	k := ws.mkU32(n)
	for u := 0; u < n; u++ {
		k[u] = modpSet(int32(fprRint(rt1[u])), p)
	}

	// F <- F - k*f, G <- G - k*g, via NTT.
	for u := 0; u < n; u++ {
		t4[u] = modpSet(int32(f[u]), p)
		t5[u] = modpSet(int32(g[u]), p)
	}
	modpNTT2(k, gm, logn, p, p0i)
	modpNTT2(t4, gm, logn, p, p0i)
	modpNTT2(t5, gm, logn, p, p0i)
	for u := 0; u < n; u++ {
		kw := modpMontymul(k[u], R2, p, p0i)
		FF[u] = modpSub(FF[u], modpMontymul(kw, t4[u], p, p0i), p)
		GG[u] = modpSub(GG[u], modpMontymul(kw, t5[u], p, p0i), p)
	}
	modpINTT2(FF, igm, logn, p, p0i)
	modpINTT2(GG, igm, logn, p, p0i)

	out := ws.mkU32(2 * n)
	for u := 0; u < n; u++ {
		out[u] = uint32(modpNorm(FF[u], p))
		out[n+u] = uint32(modpNorm(GG[u], p))
	}
	return out
}

// solveNTRU solves f*G - g*F = q. Returns F, G (rejecting any
// coefficient beyond lim in absolute value), or false.
func solveNTRU(logn uint, f, g []int8, lim int32) ([]int8, []int8, bool) {
	n := 1 << logn

	// Every temporary of the solver is registered here and wiped on
	// every exit path, success and failure alike.
	var ws ntruScratch
	defer ws.wipe()

	FG := solveNTRUDeepest(&ws, logn, f, g)
	if FG == nil {
		return nil, nil, false
	}

	// For logn <= 2, coefficients are a bit too large for the
	// depth-0 shortcut; use the intermediate solver all the way.
	if logn <= 2 {
		for depth := logn; depth > 0; {
			depth--
			FG = solveNTRUIntermediate(&ws, logn, f, g, depth, FG)
			if FG == nil {
				return nil, nil, false
			}
		}
	} else {
		for depth := logn; depth > 2; {
			depth--
			FG = solveNTRUIntermediate(&ws, logn, f, g, depth, FG)
			if FG == nil {
				return nil, nil, false
			}
		}
		FG = solveNTRUBinaryDepth1(&ws, logn, f, g, FG)
		if FG == nil {
			return nil, nil, false
		}
		FG = solveNTRUBinaryDepth0(&ws, logn, f, g, FG)
		if FG == nil {
			return nil, nil, false
		}
	}

	// F and G are return values, so they are not registered in ws; on
	// the failure paths below they already hold secret data and are
	// wiped explicitly before being discarded.
	F := make([]int8, n)
	G := make([]int8, n)
	if !polyBigToSmall(F, FG[:n], lim, logn) ||
		!polyBigToSmall(G, FG[n:], lim, logn) {
		wipe(F)
		wipe(G)
		return nil, nil, false
	}

	// Verify the NTRU equation modulo a small prime.
	p := primes[0].p
	p0i := modpNinv31(p)
	gm := ws.mkU32(n)
	igm := ws.mkU32(n)
	modpMkgm2(gm, igm, logn, primes[0].g, p, p0i)
	ft := ws.mkU32(n)
	gt := ws.mkU32(n)
	Ft := ws.mkU32(n)
	Gt := ws.mkU32(n)
	for u := 0; u < n; u++ {
		ft[u] = modpSet(int32(f[u]), p)
		gt[u] = modpSet(int32(g[u]), p)
		Ft[u] = modpSet(int32(F[u]), p)
		Gt[u] = modpSet(int32(G[u]), p)
	}
	modpNTT2(ft, gm, logn, p, p0i)
	modpNTT2(gt, gm, logn, p, p0i)
	modpNTT2(Ft, gm, logn, p, p0i)
	modpNTT2(Gt, gm, logn, p, p0i)
	r := modpMontymul(q, 1, p, p0i)
	for u := 0; u < n; u++ {
		z := modpSub(modpMontymul(ft[u], Gt[u], p, p0i),
			modpMontymul(gt[u], Ft[u], p, p0i), p)
		if z != r {
			wipe(F)
			wipe(G)
			return nil, nil, false
		}
	}

	return F, G, true
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
