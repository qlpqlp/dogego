package falcon

// FFT over the ring R[x]/(x^n+1), transliterated from the reference
// fft.c (non-AVX2 paths). A real polynomial of n coefficients is
// represented in FFT form by n/2 complex numbers: the real part of
// element k is in slot k, the imaginary part in slot k+n/2. All
// floating-point operations go through the fpr layer in the exact
// order of the C code.

func fpcAdd(aRe, aIm, bRe, bIm fpr) (fpr, fpr) {
	return fprAdd(aRe, bRe), fprAdd(aIm, bIm)
}

func fpcSub(aRe, aIm, bRe, bIm fpr) (fpr, fpr) {
	return fprSub(aRe, bRe), fprSub(aIm, bIm)
}

func fpcMul(aRe, aIm, bRe, bIm fpr) (fpr, fpr) {
	dRe := fprSub(fprMul(aRe, bRe), fprMul(aIm, bIm))
	dIm := fprAdd(fprMul(aRe, bIm), fprMul(aIm, bRe))
	return dRe, dIm
}

func fpcDiv(aRe, aIm, bRe, bIm fpr) (fpr, fpr) {
	m := fprAdd(fprSqr(bRe), fprSqr(bIm))
	m = fprInvOp(m)
	bRe = fprMul(bRe, m)
	bIm = fprMul(fprNeg(bIm), m)
	dRe := fprSub(fprMul(aRe, bRe), fprMul(aIm, bIm))
	dIm := fprAdd(fprMul(aRe, bIm), fprMul(aIm, bRe))
	return dRe, dIm
}

// fft computes the FFT in place (Zf(FFT)).
func fft(f []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	t := hn
	for u, m := uint(1), 2; u < logn; u, m = u+1, m<<1 {
		ht := t >> 1
		hm := m >> 1
		for i1, j1 := 0, 0; i1 < hm; i1, j1 = i1+1, j1+t {
			j2 := j1 + ht
			sRe := fprGmTab[((m+i1)<<1)+0]
			sIm := fprGmTab[((m+i1)<<1)+1]
			for j := j1; j < j2; j++ {
				xRe := f[j]
				xIm := f[j+hn]
				yRe := f[j+ht]
				yIm := f[j+ht+hn]
				yRe, yIm = fpcMul(yRe, yIm, sRe, sIm)
				f[j], f[j+hn] = fpcAdd(xRe, xIm, yRe, yIm)
				f[j+ht], f[j+ht+hn] = fpcSub(xRe, xIm, yRe, yIm)
			}
		}
		t = ht
	}
}

// ifft computes the inverse FFT in place (Zf(iFFT)).
func ifft(f []fpr, logn uint) {
	n := 1 << logn
	t := 1
	m := n
	hn := n >> 1
	for u := logn; u > 1; u-- {
		hm := m >> 1
		dt := t << 1
		for i1, j1 := 0, 0; j1 < hn; i1, j1 = i1+1, j1+dt {
			j2 := j1 + t
			sRe := fprGmTab[((hm+i1)<<1)+0]
			sIm := fprNeg(fprGmTab[((hm+i1)<<1)+1])
			for j := j1; j < j2; j++ {
				xRe := f[j]
				xIm := f[j+hn]
				yRe := f[j+t]
				yIm := f[j+t+hn]
				f[j], f[j+hn] = fpcAdd(xRe, xIm, yRe, yIm)
				xRe, xIm = fpcSub(xRe, xIm, yRe, yIm)
				f[j+t], f[j+t+hn] = fpcMul(xRe, xIm, sRe, sIm)
			}
		}
		t = dt
		m = hm
	}

	// The last iteration is a no-op if we divide by n/2 instead of n.
	if logn > 0 {
		ni := fprP2Tab[logn]
		for u := 0; u < n; u++ {
			f[u] = fprMul(f[u], ni)
		}
	}
}

func polyAdd(a, b []fpr, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		a[u] = fprAdd(a[u], b[u])
	}
}

func polySub(a, b []fpr, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		a[u] = fprSub(a[u], b[u])
	}
}

func polyNeg(a []fpr, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		a[u] = fprNeg(a[u])
	}
}

func polyMulFFT(a, b []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		a[u], a[u+hn] = fpcMul(a[u], a[u+hn], b[u], b[u+hn])
	}
}

// polyMulAdjFFT sets a <- a*adj(b).
func polyMulAdjFFT(a, b []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		a[u], a[u+hn] = fpcMul(a[u], a[u+hn], b[u], fprNeg(b[u+hn]))
	}
}

// polyMulSelfAdjFFT sets a <- a*adj(a) (real values only).
func polyMulSelfAdjFFT(a []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		aRe := a[u]
		aIm := a[u+hn]
		a[u] = fprAdd(fprSqr(aRe), fprSqr(aIm))
		a[u+hn] = fprZero
	}
}

func polyMulConst(a []fpr, x fpr, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		a[u] = fprMul(a[u], x)
	}
}

// polyAdjFFT sets a <- adj(a) (in FFT form: negate imaginary parts).
func polyAdjFFT(a []fpr, logn uint) {
	n := 1 << logn
	for u := n >> 1; u < n; u++ {
		a[u] = fprNeg(a[u])
	}
}

// polyInvnorm2FFT sets d <- 1/(a*adj(a) + b*adj(b)); d is half-length
// (the result is auto-adjoint, hence real).
func polyInvnorm2FFT(d, a, b []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		aRe := a[u]
		aIm := a[u+hn]
		bRe := b[u]
		bIm := b[u+hn]
		d[u] = fprInvOp(fprAdd(
			fprAdd(fprSqr(aRe), fprSqr(aIm)),
			fprAdd(fprSqr(bRe), fprSqr(bIm))))
	}
}

// polyAddMuladjFFT sets d <- F*adj(f) + G*adj(g).
func polyAddMuladjFFT(d, F, G, f, g []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		FRe := F[u]
		FIm := F[u+hn]
		GRe := G[u]
		GIm := G[u+hn]
		fRe := f[u]
		fIm := f[u+hn]
		gRe := g[u]
		gIm := g[u+hn]

		aRe, aIm := fpcMul(FRe, FIm, fRe, fprNeg(fIm))
		bRe, bIm := fpcMul(GRe, GIm, gRe, fprNeg(gIm))
		d[u] = fprAdd(aRe, bRe)
		d[u+hn] = fprAdd(aIm, bIm)
	}
}

// polyMulAutoadjFFT sets a <- a*b where b is auto-adjoint (b is
// half-length, real values only).
func polyMulAutoadjFFT(a, b []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		a[u] = fprMul(a[u], b[u])
		a[u+hn] = fprMul(a[u+hn], b[u])
	}
}

// polyDivAutoadjFFT sets a <- a/b where b is auto-adjoint (b is
// half-length, real values only).
func polyDivAutoadjFFT(a, b []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		ib := fprInvOp(b[u])
		a[u] = fprMul(a[u], ib)
		a[u+hn] = fprMul(a[u+hn], ib)
	}
}

// polyLDLFFT decomposes the self-adjoint Gram matrix G = [[g00, g01],
// [adj(g01), g11]] into LDL: g01 receives l10 and g11 receives d11
// (g00 is unchanged).
func polyLDLFFT(g00, g01, g11 []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	for u := 0; u < hn; u++ {
		g00Re := g00[u]
		g00Im := g00[u+hn]
		g01Re := g01[u]
		g01Im := g01[u+hn]
		g11Re := g11[u]
		g11Im := g11[u+hn]
		muRe, muIm := fpcDiv(g01Re, g01Im, g00Re, g00Im)
		g01Re, g01Im = fpcMul(muRe, muIm, g01Re, fprNeg(g01Im))
		g11[u], g11[u+hn] = fpcSub(g11Re, g11Im, g01Re, g01Im)
		g01[u] = muRe
		g01[u+hn] = fprNeg(muIm)
	}
}

// polySplitFFT splits f (FFT form, degree 2^logn) into its even and
// odd sub-polynomials f0 and f1 (FFT form, degree 2^(logn-1)).
func polySplitFFT(f0, f1, f []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	qn := hn >> 1

	// Extra copies handle the special case logn = 1 (the loop is
	// skipped).
	f0[0] = f[0]
	f1[0] = f[hn]

	for u := 0; u < qn; u++ {
		aRe := f[(u<<1)+0]
		aIm := f[(u<<1)+0+hn]
		bRe := f[(u<<1)+1]
		bIm := f[(u<<1)+1+hn]

		tRe, tIm := fpcAdd(aRe, aIm, bRe, bIm)
		f0[u] = fprHalf(tRe)
		f0[u+qn] = fprHalf(tIm)

		tRe, tIm = fpcSub(aRe, aIm, bRe, bIm)
		tRe, tIm = fpcMul(tRe, tIm,
			fprGmTab[((u+hn)<<1)+0],
			fprNeg(fprGmTab[((u+hn)<<1)+1]))
		f1[u] = fprHalf(tRe)
		f1[u+qn] = fprHalf(tIm)
	}
}

// polyMergeFFT is the inverse of polySplitFFT.
func polyMergeFFT(f, f0, f1 []fpr, logn uint) {
	n := 1 << logn
	hn := n >> 1
	qn := hn >> 1

	f[0] = f0[0]
	f[hn] = f1[0]

	for u := 0; u < qn; u++ {
		aRe := f0[u]
		aIm := f0[u+qn]
		bRe, bIm := fpcMul(f1[u], f1[u+qn],
			fprGmTab[((u+hn)<<1)+0],
			fprGmTab[((u+hn)<<1)+1])
		tRe, tIm := fpcAdd(aRe, aIm, bRe, bIm)
		f[(u<<1)+0] = tRe
		f[(u<<1)+0+hn] = tIm
		tRe, tIm = fpcSub(aRe, aIm, bRe, bIm)
		f[(u<<1)+1] = tRe
		f[(u<<1)+1+hn] = tIm
	}
}
