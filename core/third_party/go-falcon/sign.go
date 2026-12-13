package falcon

import "io"

// Signature generation core, transliterated from the reference sign.c
// (dynamic-key path: the LDL tree is built on the fly during the Fast
// Fourier sampling recursion).

func smallintsToFpr(r []fpr, t []int8, logn uint) {
	n := 1 << logn
	for u := 0; u < n; u++ {
		r[u] = fprOf(int64(t[u]))
	}
}

// ffSamplingFFTDyntree performs Fast Fourier sampling of target vector
// (t0, t1) using the Gram matrix (g00, g01, g11), splitting and
// LDL-decomposing on the fly. Results are written over (t0, t1). All
// slices have 2^logn elements; tmp must have room for 4*2^logn.
func ffSamplingFFTDyntree(sc *samplerContext,
	t0, t1, g00, g01, g11 []fpr, origLogn, logn uint, tmp []fpr) {

	// Deepest level: the LDL tree leaf is g00 (length 1), normalized
	// with regard to sigma.
	if logn == 0 {
		leaf := g00[0]
		leaf = fprMul(fprSqrt(leaf), fprInvSigma[origLogn])
		t0[0] = fprOf(int64(samplerZ(sc, t0[0], leaf)))
		t1[0] = fprOf(int64(samplerZ(sc, t1[0], leaf)))
		return
	}

	n := 1 << logn
	hn := n >> 1

	// Decompose G into LDL; we keep d00 (= g00), d11 and l10, in place.
	polyLDLFFT(g00, g01, g11, logn)

	// Split d00 and d11 into half-size quasi-cyclic Gram matrices,
	// and save l10 in tmp.
	polySplitFFT(tmp, tmp[hn:], g00, logn)
	copy(g00[:n], tmp[:n])
	polySplitFFT(tmp, tmp[hn:], g11, logn)
	copy(g11[:n], tmp[:n])
	copy(tmp[:n], g01[:n])
	copy(g01[:hn], g00[:hn])
	copy(g01[hn:n], g11[:hn])

	// Left sub-tree: g00, g00+hn, g01; right sub-tree: g11, g11+hn,
	// g01+hn; l10 is in tmp.

	// First recursion: split t1, use the right sub-tree, merge into
	// tmp+2n.
	z1 := tmp[n:]
	polySplitFFT(z1, z1[hn:], t1, logn)
	ffSamplingFFTDyntree(sc, z1, z1[hn:],
		g11, g11[hn:], g01[hn:], origLogn, logn-1, z1[n:])
	polyMergeFFT(tmp[n<<1:], z1, z1[hn:], logn)

	// Compute tb0 = t0 + (t1 - z1) * l10; z1 replaces t1, tb0 is in t0.
	copy(z1[:n], t1[:n])
	polySub(z1, tmp[n<<1:], logn)
	copy(t1[:n], tmp[n<<1:][:n])
	polyMulFFT(tmp, z1, logn)
	polyAdd(t0, tmp, logn)

	// Second recursion: split tb0, use the left sub-tree.
	z0 := tmp
	polySplitFFT(z0, z0[hn:], t0, logn)
	ffSamplingFFTDyntree(sc, z0, z0[hn:],
		g00, g00[hn:], g01, origLogn, logn-1, z0[n:])
	polyMergeFFT(t0, z0, z0[hn:], logn)
}

// doSignDyn attempts one signature computation over hashed message hm
// with private key (f, g, F, G). On success, s2 receives the second
// short vector and true is returned; on failure (vector not short
// enough) it returns false and the caller retries. tmp must have room
// for 9*2^logn fpr values. Bit-exact port of do_sign_dyn.
func doSignDyn(sc *samplerContext, s2 []int16,
	f, g, F, G []int8, hm []uint16, logn uint, tmp []fpr) bool {

	n := 1 << logn

	// Lattice basis is B = [[g, -f], [G, -F]], in FFT form.
	b00 := tmp[:n]
	b01 := tmp[n : n*2]
	b10 := tmp[n*2 : n*3]
	b11 := tmp[n*3 : n*4]
	smallintsToFpr(b01, f, logn)
	smallintsToFpr(b00, g, logn)
	smallintsToFpr(b11, F, logn)
	smallintsToFpr(b10, G, logn)
	fft(b01, logn)
	fft(b00, logn)
	fft(b11, logn)
	fft(b10, logn)
	polyNeg(b01, logn)
	polyNeg(b11, logn)

	// Compute the Gram matrix G = B*B~:
	//   g00 = b00*adj(b00) + b01*adj(b01)
	//   g01 = b00*adj(b10) + b01*adj(b11)
	//   g11 = b10*adj(b10) + b11*adj(b11)
	// The matrix replaces B, keeping b01 and b11 for the target
	// vector computation.
	t0 := tmp[n*4 : n*5]
	t1 := tmp[n*5 : n*6]

	copy(t0, b01)
	polyMulSelfAdjFFT(t0, logn) // t0 <- b01*adj(b01)

	copy(t1, b00)
	polyMulAdjFFT(t1, b10, logn)  // t1 <- b00*adj(b10)
	polyMulSelfAdjFFT(b00, logn)  // b00 <- b00*adj(b00)
	polyAdd(b00, t0, logn)        // b00 <- g00
	copy(t0, b01)                 //
	polyMulAdjFFT(b01, b11, logn) // b01 <- b01*adj(b11)
	polyAdd(b01, t1, logn)        // b01 <- g01

	polyMulSelfAdjFFT(b10, logn) // b10 <- b10*adj(b10)
	copy(t1, b11)
	polyMulSelfAdjFFT(t1, logn) // t1 <- b11*adj(b11)
	polyAdd(b10, t1, logn)      // b10 <- g11

	// Layout: g00 g01 g11 b11 b01 t0 t1
	g00 := b00
	g01 := b01
	g11 := b10
	b01 = t0
	t0 = tmp[n*5 : n*6]
	t1 = tmp[n*6 : n*7]

	// Target vector is [hm, 0], normalized with regard to q.
	for u := 0; u < n; u++ {
		t0[u] = fprOf(int64(hm[u]))
	}
	for u := 0; u < n; u++ {
		t1[u] = fprZero
	}

	fft(t0, logn)
	ni := fprInverseOfQ
	copy(t1, t0)
	polyMulFFT(t1, b01, logn)
	polyMulConst(t1, fprNeg(ni), logn)
	polyMulFFT(t0, b11, logn)
	polyMulConst(t0, ni, logn)

	// Discard b01 and b11; move (t0, t1) down.
	// Layout: g00 g01 g11 t0 t1
	copy(tmp[n*3:n*5], tmp[n*5:n*7])
	t0 = tmp[n*3 : n*4]
	t1 = tmp[n*4 : n*5]

	// Fast Fourier sampling; result written over (t0, t1).
	ffSamplingFFTDyntree(sc, t0, t1, g00, g01, g11, logn, logn, tmp[n*5:])

	// Rearrange layout to b00 b01 b10 b11 t0 t1; the basis was not
	// preserved, so recompute it.
	copy(tmp[n*4:n*6], tmp[n*3:n*5])
	b00 = tmp[:n]
	b01 = tmp[n : n*2]
	b10 = tmp[n*2 : n*3]
	b11 = tmp[n*3 : n*4]
	t0 = tmp[n*4 : n*5]
	t1 = tmp[n*5 : n*6]
	smallintsToFpr(b01, f, logn)
	smallintsToFpr(b00, g, logn)
	smallintsToFpr(b11, F, logn)
	smallintsToFpr(b10, G, logn)
	fft(b01, logn)
	fft(b00, logn)
	fft(b11, logn)
	fft(b10, logn)
	polyNeg(b01, logn)
	polyNeg(b11, logn)
	tx := tmp[n*6 : n*7]
	ty := tmp[n*7 : n*8]

	// Get the lattice point corresponding to the sampled vector.
	copy(tx, t0)
	copy(ty, t1)
	polyMulFFT(tx, b00, logn)
	polyMulFFT(ty, b10, logn)
	polyAdd(tx, ty, logn)
	copy(ty, t0)
	polyMulFFT(ty, b01, logn)

	copy(t0, tx)
	polyMulFFT(t1, b11, logn)
	polyAdd(t1, ty, logn)
	ifft(t0, logn)
	ifft(t1, logn)

	// The C code stores s1 into tmp for its squared-norm computation;
	// only the norm is needed, so s1 (secret) is never materialized.
	sqn := uint32(0)
	ng := uint32(0)
	for u := 0; u < n; u++ {
		z := int32(hm[u]) - int32(fprRint(t0[u]))
		sqn += uint32(z * z)
		ng |= sqn
	}
	sqn |= -(ng >> 31)

	// A rejected candidate must not linger: it correlates with the
	// secret key even though an accepted s2 is public.
	s2tmp := make([]int16, n)
	defer wipe(s2tmp)
	for u := 0; u < n; u++ {
		s2tmp[u] = int16(-fprRint(t1[u]))
	}
	if isShortHalf(sqn, s2tmp, logn) {
		copy(s2, s2tmp)
		return true
	}
	return false
}

// signDyn produces a signature of hm, retrying (with a fresh PRNG
// seeding from rng) until the sampled vector is short enough.
// Bit-exact port of Zf(sign_dyn).
func signDyn(sig []int16, rng io.Reader,
	f, g, F, G []int8, hm []uint16, logn uint) error {

	tmp := make([]fpr, 9*(1<<logn))
	defer wipe(tmp)
	for {
		// The sampler state is wiped explicitly after every attempt
		// (a defer here would accumulate until signing finishes).
		var sc samplerContext
		sc.sigmaMin = fprSigmaMin(logn)
		if err := sc.p.init(rng); err != nil {
			sc.wipe()
			return err
		}
		ok := doSignDyn(&sc, sig, f, g, F, G, hm, logn, tmp)
		sc.wipe()
		if ok {
			return nil
		}
	}
}
