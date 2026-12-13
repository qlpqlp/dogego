package falcon

// samplerContext mirrors the C sampler_context: a PRNG plus the
// sigma_min lower bound for the current degree.
type samplerContext struct {
	p        prng
	sigmaMin fpr
}

// wipe zeroes the sampler's PRNG state (sigmaMin is a public
// per-degree constant, cleared anyway for uniformity).
func (sc *samplerContext) wipe() {
	sc.p.wipe()
	sc.sigmaMin = 0
}

// berExp samples a bit with probability ccs*exp(-x) (for x >= 0),
// consuming PRNG bytes lazily, one at a time, high byte first.
// Bit-exact port of BerExp in sign.c.
func berExp(p *prng, x, ccs fpr) int {
	// Reduce x modulo log(2): x = s*log(2) + r, 0 <= r < log(2).
	s := int(fprTrunc(fprMul(x, fprInvLog2)))
	r := fprSub(x, fprMul(fprOf(int64(s)), fprLog2))

	// Saturate s at 63.
	sw := uint32(s)
	sw ^= (sw ^ 63) & -((63 - sw) >> 31)
	s = int(sw)

	// exp(-x) = 2^(-s)*exp(-r), scaled to 2^64.
	z := ((fprExpmP63(r, ccs) << 1) - 1) >> uint(s)

	// Lazy comparison against PRNG bytes.
	var w uint32
	for i := 64; ; {
		i -= 8
		w = uint32(p.getU8()) - (uint32(z>>uint(i)) & 0xFF)
		if !(w == 0 && i > 0) {
			break
		}
	}
	return int(w >> 31)
}

// samplerZ samples an integer along a discrete Gaussian of center mu
// and inverse standard deviation isigma (as binary64 bit patterns).
// Bit-exact port of falcon_inner_sampler (Zf(sampler) in sign.c).
func samplerZ(sc *samplerContext, mu, isigma fpr) int32 {
	// Split the center: mu = s + r with s integer, 0 <= r < 1.
	s := int(fprFloor(mu))
	r := fprSub(mu, fprOf(int64(s)))

	// dss = 1/(2*sigma^2) = 0.5*(isigma^2).
	dss := fprHalf(fprSqr(isigma))

	// ccs = sigma_min / sigma = sigma_min * isigma.
	ccs := fprMul(isigma, sc.sigmaMin)

	for {
		// Sample z0 from the half-Gaussian, and a bit b making the
		// distribution bimodal: z = z0+1 if b=1, z = -z0 otherwise.
		z0 := int(gaussian0(&sc.p))
		b := int(sc.p.getU8()) & 1
		z := b + ((b<<1)-1)*z0

		// Rejection sampling: accept with probability
		// ccs*exp(-x), x = ((z-r)^2)*dss - (z0^2)/(2*sigma0^2).
		x := fprMul(fprSqr(fprSub(fprOf(int64(z)), r)), dss)
		x = fprSub(x, fprMul(fprOf(int64(z0*z0)), fprInv2SqrSigma0))
		if berExp(&sc.p, x, ccs) != 0 {
			// Sampling was done on center r; actual center is mu = s+r.
			return int32(s + z)
		}
	}
}
