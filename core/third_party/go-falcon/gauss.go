package falcon

// gaussian0Dist is the reverse cumulative distribution table for the
// half-Gaussian of standard deviation 1.8205 with 72-bit precision,
// as three 24-bit limbs (high to low) per entry. Copied verbatim from
// the reference sign.c.
var gaussian0Dist = [54]uint32{
	10745844, 3068844, 3741698,
	5559083, 1580863, 8248194,
	2260429, 13669192, 2736639,
	708981, 4421575, 10046180,
	169348, 7122675, 4136815,
	30538, 13063405, 7650655,
	4132, 14505003, 7826148,
	417, 16768101, 11363290,
	31, 8444042, 8086568,
	1, 12844466, 265321,
	0, 1232676, 13644283,
	0, 38047, 9111839,
	0, 870, 6138264,
	0, 14, 12545723,
	0, 0, 3104126,
	0, 0, 28824,
	0, 0, 198,
	0, 0, 1,
}

// gaussian0 samples a non-negative integer along a half-Gaussian
// distribution centered on zero with standard deviation 1.8205,
// consuming exactly one u64 and one u8 from the PRNG. Bit-exact port
// of falcon_inner_gaussian0_sampler (non-AVX2 path).
func gaussian0(p *prng) int32 {
	lo := p.getU64()
	hi := uint32(p.getU8())
	v0 := uint32(lo) & 0xFFFFFF
	v1 := uint32(lo>>24) & 0xFFFFFF
	v2 := uint32(lo>>48) | hi<<16

	z := int32(0)
	for u := 0; u < len(gaussian0Dist); u += 3 {
		w0 := gaussian0Dist[u+2]
		w1 := gaussian0Dist[u+1]
		w2 := gaussian0Dist[u]
		cc := (v0 - w0) >> 31
		cc = (v1 - w1 - cc) >> 31
		cc = (v2 - w2 - cc) >> 31
		z += int32(cc)
	}
	return z
}
