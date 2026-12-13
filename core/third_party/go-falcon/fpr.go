package falcon

import "math/bits"

// Integer-only emulation of IEEE-754 binary64 arithmetic, transliterated
// from the FPEMU engine of the reference C implementation (fpr.h/fpr.c).
// A value of type fpr is the standard binary64 bit pattern held in a
// uint64. falcon-det.pdf strongly recommends this engine because it is
// deterministic on every platform by construction: no FMA contraction,
// no extended precision, no dependence on the host FPU. Operands that
// would produce infinities, NaNs or subnormals are outside the caller's
// contract, exactly as in the C code.
//
// The C code's constant-time idioms (masked shifts, branchless selects)
// are preserved, and the property is enforced on the machine code, not
// assumed: on amd64 and arm64, TestFprBranchless disassembles the
// compiled fpr layer (this file plus the build-tagged fprNorm64 in
// fpr_norm64_clz.go / fpr_norm64_portable.go) and fails if any
// function contains a conditional branch, with no exceptions; other
// architectures rely on the same branch-free constructions without
// machine verification. The C code's fixed-trip-count loops (fprDiv, fprSqrt,
// fprExpmP63) are fully unrolled so no loop back-edge remains, and
// every function is marked //go:nosplit, which removes the stack-growth
// check from the prologue. Stack safety is not lost by this: the Go
// linker statically computes the worst-case stack usage of every
// nosplit call chain and refuses to link a program in which one could
// exceed the guard space reserved below every goroutine stack bound,
// so overflow is ruled out at build time instead of checked at run
// time.

type fpr = uint64

// (bits is used for value-equivalent fast paths of the C code's
// 32-bit-portable multiplies; see fprMul and fprMulTop.)

const (
	fprQ             fpr = 4667981563525332992
	fprInverseOfQ    fpr = 4545632735260551042
	fprInv2SqrSigma0 fpr = 4594603506513722306
	fprLog2          fpr = 4604418534313441775
	fprInvLog2       fpr = 4609176140021203710
	fprBnormMax      fpr = 4670353323383631276
	fprZero          fpr = 0
	fprOne           fpr = 4607182418800017408
	fprTwo           fpr = 4611686018427387904
	fprOneHalf       fpr = 4602678819172646912
	fprInvSqrt2      fpr = 4604544271217802189
	fprInvSqrt8      fpr = 4600040671590431693
	fprPtwo31        fpr = 4746794007248502784
	fprPtwo31m1      fpr = 4746794007244308480
	fprMtwo31m1      fpr = 13970166044099084288
	fprPtwo63m1      fpr = 4890909195324358656
	fprMtwo63m1      fpr = 14114281232179134464
	fprPtwo63        fpr = 4890909195324358656
)

var fprInvSigma = [11]fpr{
	0, // unused
	4574611497772390042,
	4574501679055810265,
	4574396282908341804,
	4574245855758572086,
	4574103865040221165,
	4573969550563515544,
	4573842244705920822,
	4573721358406441454,
	4573606369665796042,
	4573496814039276259,
}

// fprURsh right-shifts by a possibly secret count in 0..63.
//
//go:nosplit
func fprURsh(x uint64, n int) uint64 {
	x ^= (x ^ (x >> 32)) & -uint64(n>>5)
	return x >> (n & 31)
}

// fprIRsh is the signed (arithmetic) variant of fprURsh.
//
//go:nosplit
func fprIRsh(x int64, n int) int64 {
	x ^= (x ^ (x >> 32)) & -int64(n>>5)
	return x >> (n & 31)
}

// fprULsh left-shifts by a possibly secret count in 0..63.
//
//go:nosplit
func fprULsh(x uint64, n int) uint64 {
	x ^= (x ^ (x << 32)) & -uint64(n>>5)
	return x << (n & 31)
}

// fprNorm64 normalizes m to the 2^63..2^64-1 range by left-shifting,
// adjusting e accordingly (FPR_NORM64 in the C code). If m is 0 it
// stays 0, with e reduced by 63 - exactly the C macro's effect. Two
// value-equivalent implementations exist, selected by build tag:
// a count-leading-zeros form on the architectures whose machine code
// TestFprBranchless verifies (fpr_norm64_clz.go), and the C macro's
// masked ladder everywhere else (fpr_norm64_portable.go).

// fprNorm64Ladder is the C macro's six-step masked ladder. It uses
// only XOR/AND/add and constant-count shifts, so it decomposes into
// branch-free 32-bit operations on 32-bit targets - the reason the C
// reference uses this construction for portable constant time. It is
// the fprNorm64 implementation on architectures without a verified
// branch-free count-leading-zeros lowering, and is compiled (and
// checked against the CLZ form) on all architectures.
//
//go:nosplit
func fprNorm64Ladder(m uint64, e int) (uint64, int) {
	e -= 63

	nt := uint32(m >> 32)
	nt = (nt | -nt) >> 31
	m ^= (m ^ (m << 32)) & (uint64(nt) - 1)
	e += int(nt << 5)

	nt = uint32(m >> 48)
	nt = (nt | -nt) >> 31
	m ^= (m ^ (m << 16)) & (uint64(nt) - 1)
	e += int(nt << 4)

	nt = uint32(m >> 56)
	nt = (nt | -nt) >> 31
	m ^= (m ^ (m << 8)) & (uint64(nt) - 1)
	e += int(nt << 3)

	nt = uint32(m >> 60)
	nt = (nt | -nt) >> 31
	m ^= (m ^ (m << 4)) & (uint64(nt) - 1)
	e += int(nt << 2)

	nt = uint32(m >> 62)
	nt = (nt | -nt) >> 31
	m ^= (m ^ (m << 2)) & (uint64(nt) - 1)
	e += int(nt << 1)

	nt = uint32(m >> 63)
	m ^= (m ^ (m << 1)) & (uint64(nt) - 1)
	e += int(nt)

	return m, e
}

// fprMk packs sign s (0 or 1), unbiased exponent e and mantissa m
// (2^54..2^55-1, or 0) into a binary64 value with round-to-nearest-even
// on the two low bits of m (FPR() in the C code).
//
//go:nosplit
func fprMk(s int, e int, m uint64) fpr {
	e += 1076
	t := uint32(e) >> 31
	m &= uint64(t) - 1

	t = uint32(m >> 54)
	e &= -int(t)

	x := ((uint64(s) << 63) | (m >> 2)) + (uint64(uint32(e)) << 52)

	f := uint(m) & 7
	x += uint64((0xC8 >> f) & 1)
	return x
}

// fprScaled returns i * 2^sc as a binary64 value. i must not be -2^63.
//
//go:nosplit
func fprScaled(i int64, sc int) fpr {
	s := int(uint64(i) >> 63)
	i ^= -int64(s)
	i += int64(s)

	m := uint64(i)
	e := 9 + sc
	m, e = fprNorm64(m, e)

	m |= uint64(uint32(m)&0x1FF) + 0x1FF
	m >>= 9

	t := uint32(uint64(i|-i) >> 63)
	m &= -uint64(t)
	e &= -int(t)

	return fprMk(s, e, m)
}

//go:nosplit
func fprOf(i int64) fpr {
	return fprScaled(i, 0)
}

// fprRint rounds to the nearest integer (ties to even); the value is
// assumed to fit in -(2^63-1)..+(2^63-1).
//
//go:nosplit
func fprRint(x fpr) int64 {
	m := ((x << 10) | (uint64(1) << 62)) & ((uint64(1) << 63) - 1)
	e := 1085 - (int(x>>52) & 0x7FF)

	m &= -uint64(uint32(e-64) >> 31)
	e &= 63

	d := fprULsh(m, 63-e)
	dd := uint32(d) | (uint32(d>>32) & 0x1FFFFFFF)
	f := uint32(d>>61) | ((dd | -dd) >> 31)
	m = fprURsh(m, e) + uint64((0xC8>>f)&1)

	s := uint32(x >> 63)
	return (int64(m) ^ -int64(s)) + int64(s)
}

// fprFloor rounds toward minus infinity.
//
//go:nosplit
func fprFloor(x fpr) int64 {
	e := int(x>>52) & 0x7FF
	t := x >> 63
	xi := int64(((x << 10) | (uint64(1) << 62)) & ((uint64(1) << 63) - 1))
	xi = (xi ^ -int64(t)) + int64(t)
	cc := 1085 - e

	xi = fprIRsh(xi, cc&63)

	xi ^= (xi ^ -int64(t)) & -int64(uint32(63-cc)>>31)
	return xi
}

// fprTrunc rounds toward zero.
//
//go:nosplit
func fprTrunc(x fpr) int64 {
	e := int(x>>52) & 0x7FF
	xu := ((x << 10) | (uint64(1) << 62)) & ((uint64(1) << 63) - 1)
	cc := 1085 - e
	xu = fprURsh(xu, cc&63)

	xu &= -uint64(uint32(cc-64) >> 31)

	t := x >> 63
	xu = (xu ^ -t) + t
	return int64(xu)
}

//go:nosplit
func fprAdd(x, y fpr) fpr {
	// Ensure x has the larger absolute value; if the absolute values
	// are equal and x is negative, swap as well (so an exact
	// cancellation yields +0).
	m := (uint64(1) << 63) - 1
	za := (x & m) - (y & m)
	cs := uint32(za>>63) | ((1 - uint32(-za>>63)) & uint32(x>>63))
	m = (x ^ y) & -uint64(cs)
	x ^= m
	y ^= m

	// Extract signs, exponents, and mantissas scaled to 2^55..2^56-1.
	ex := int(x >> 52)
	sx := ex >> 11
	ex &= 0x7FF
	m = uint64(uint32((ex+0x7FF)>>11)) << 52
	xu := ((x & ((uint64(1) << 52) - 1)) | m) << 3
	ex -= 1078
	ey := int(y >> 52)
	sy := ey >> 11
	ey &= 0x7FF
	m = uint64(uint32((ey+0x7FF)>>11)) << 52
	yu := ((y & ((uint64(1) << 52) - 1)) | m) << 3
	ey -= 1078

	cc := ex - ey
	yu &= -uint64(uint32(cc-60) >> 31)
	cc &= 63

	// Lowest bit of yu is sticky.
	m = fprULsh(1, cc) - 1
	yu |= (yu & m) + m
	yu = fprURsh(yu, cc)

	xu += yu - ((yu << 1) & -uint64(sx^sy))

	xu, ex = fprNorm64(xu, ex)

	xu |= uint64(uint32(xu)&0x1FF) + 0x1FF
	xu >>= 9
	ex += 9

	return fprMk(sx, ex, xu)
}

//go:nosplit
func fprSub(x, y fpr) fpr {
	return fprAdd(x, y^(uint64(1)<<63))
}

//go:nosplit
func fprNeg(x fpr) fpr {
	return x ^ (uint64(1) << 63)
}

//go:nosplit
func fprHalf(x fpr) fpr {
	x -= uint64(1) << 52
	t := ((uint32(x>>52) & 0x7FF) + 1) >> 11
	x &= uint64(t) - 1
	return x
}

//go:nosplit
func fprDouble(x fpr) fpr {
	x += uint64(((uint(x>>52)&0x7FF)+0x7FF)>>11) << 52
	return x
}

//go:nosplit
func fprMul(x, y fpr) fpr {
	xu := (x & ((uint64(1) << 52) - 1)) | (uint64(1) << 52)
	yu := (y & ((uint64(1) << 52) - 1)) | (uint64(1) << 52)

	// Exact 106-bit product; the C code assembles it from 25-bit
	// limbs for 32-bit portability, a single 64x64->128 multiply is
	// value-equivalent: zu is the product shifted right by 50 bits,
	// with the low bit made sticky from the 50 dropped bits.
	hi, lo := bits.Mul64(xu, yu)
	zu := (hi << 14) | (lo >> 50)
	lo &= (uint64(1) << 50) - 1
	zu |= (lo | -lo) >> 63

	// Conditional normalization to 2^54..2^55-1 with sticky bit.
	zv := (zu >> 1) | (zu & 1)
	w := zu >> 55
	zu ^= (zu ^ zv) & -w

	ex := int((x >> 52) & 0x7FF)
	ey := int((y >> 52) & 0x7FF)
	e := ex + ey - 2100 + int(w)

	s := int((x ^ y) >> 63)

	d := ((ex + 0x7FF) & (ey + 0x7FF)) >> 11
	zu &= -uint64(d)

	return fprMk(s, e, zu)
}

//go:nosplit
func fprSqr(x fpr) fpr {
	return fprMul(x, x)
}

// fprDivStep is one bit of the restoring division in fprDiv, written
// once so the 55 steps can be fully unrolled: with no loop there is no
// back-edge, and the compiled function contains no branch at all.
//
//go:nosplit
func fprDivStep(xu, yu, q uint64) (uint64, uint64) {
	b := ((xu - yu) >> 63) - 1
	xu -= b & yu
	q |= b & 1
	return xu << 1, q << 1
}

//go:nosplit
func fprDiv(x, y fpr) fpr {
	xu := (x & ((uint64(1) << 52) - 1)) | (uint64(1) << 52)
	yu := (y & ((uint64(1) << 52) - 1)) | (uint64(1) << 52)

	// Bit-by-bit division, 55 bits, fully unrolled.
	var q uint64
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)
	xu, q = fprDivStep(xu, yu, q)

	// 56th bit is sticky (set iff remainder non-zero).
	q |= (xu | -xu) >> 63

	q2 := (q >> 1) | (q & 1)
	w := q >> 55
	q ^= (q ^ q2) & -w

	ex := int((x >> 52) & 0x7FF)
	ey := int((y >> 52) & 0x7FF)
	e := ex - ey - 55 + int(w)

	s := int((x ^ y) >> 63)

	d := (ex + 0x7FF) >> 11
	s &= d
	e &= -d
	q &= -uint64(d)

	return fprMk(s, e, q)
}

//go:nosplit
func fprInvOp(x fpr) fpr {
	return fprDiv(fprOne, x)
}

// fprSqrtStep is one bit of the square root extraction in fprSqrt,
// unrolled for the same reason as fprDivStep.
//
//go:nosplit
func fprSqrtStep(xu, q, s, r uint64) (uint64, uint64, uint64, uint64) {
	t := s + r
	b := ((xu - t) >> 63) - 1
	s += (r << 1) & b
	xu -= t & b
	q += r & b
	return xu << 1, q, s, r >> 1
}

//go:nosplit
func fprSqrt(x fpr) fpr {
	xu := (x & ((uint64(1) << 52) - 1)) | (uint64(1) << 52)
	ex := int((x >> 52) & 0x7FF)
	e := ex - 1023

	// If the exponent is odd, double the mantissa; halve the exponent.
	xu += xu & -uint64(e&1)
	e >>= 1

	xu <<= 1

	// Mantissa now in 2^53..2^55-1 (value in [1,4) with 53 fractional
	// bits); square root bit by bit, 54 steps fully unrolled.
	var q, s uint64
	r := uint64(1) << 53
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)
	xu, q, s, r = fprSqrtStep(xu, q, s, r)

	q <<= 1
	q |= (xu | -xu) >> 63

	e -= 54

	q &= -uint64((ex + 0x7FF) >> 11)

	return fprMk(0, e, q)
}

// fprLt reports x < y (1 or 0). The C code relies on the compiler
// turning the < and > operators into flag-setting instructions; Go has
// no bool-to-int conversion, so the signed comparisons are computed
// arithmetically instead (sign of the difference, corrected for
// overflow - Hacker's Delight 2-12), which is branchless by
// construction.
//
//go:nosplit
func fprLt(x, y fpr) int {
	sx := int64(x)
	sy := int64(y)
	d := sx - sy
	cc0 := int(uint64(d^((sx^sy)&(d^sx))) >> 63)
	d = sy - sx
	cc1 := int(uint64(d^((sy^sx)&(d^sy))) >> 63)
	return cc0 ^ ((cc0 ^ cc1) & int((x&y)>>63))
}

// fprMulTop returns the top 64 bits of the 128-bit product z*y. The C
// code assembles it from 32-bit limbs for portability; that limb
// arithmetic computes the exact high word, so the single-instruction
// bits.Mul64 is value-equivalent.
//
//go:nosplit
func fprMulTop(z, y uint64) uint64 {
	hi, _ := bits.Mul64(z, y)
	return hi
}

// fprExpmP63 computes ccs*exp(-x), scaled up by 2^63, for 0 <= x < ln 2.
// Polynomial approximation from FACCT (coefficients expC[0..12] in the
// C code), evaluated in 64-bit fixed point with the Horner recurrence
// unrolled for the same reason as fprDivStep.
//
//go:nosplit
func fprExpmP63(x, ccs fpr) uint64 {
	y := uint64(0x00000004741183A3)
	z := uint64(fprTrunc(fprMul(x, fprPtwo63))) << 1
	y = 0x00000036548CFC06 - fprMulTop(z, y)
	y = 0x0000024FDCBF140A - fprMulTop(z, y)
	y = 0x0000171D939DE045 - fprMulTop(z, y)
	y = 0x0000D00CF58F6F84 - fprMulTop(z, y)
	y = 0x000680681CF796E3 - fprMulTop(z, y)
	y = 0x002D82D8305B0FEA - fprMulTop(z, y)
	y = 0x011111110E066FD0 - fprMulTop(z, y)
	y = 0x0555555555070F00 - fprMulTop(z, y)
	y = 0x155555555581FF00 - fprMulTop(z, y)
	y = 0x400000000002B400 - fprMulTop(z, y)
	y = 0x7FFFFFFFFFFF4800 - fprMulTop(z, y)
	y = 0x8000000000000000 - fprMulTop(z, y)

	// Apply the ccs scaling factor, also in fixed point.
	z = uint64(fprTrunc(fprMul(ccs, fprPtwo63))) << 1
	return fprMulTop(z, y)
}
