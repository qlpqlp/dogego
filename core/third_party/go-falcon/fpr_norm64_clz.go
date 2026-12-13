//go:build amd64 || arm64

package falcon

import "math/bits"

// fprNorm64 in count-leading-zeros form, used only on the
// architectures whose compiled fpr code TestFprBranchless disassembles
// and verifies branch-free. On these targets bits.LeadingZeros64 is a
// single branch-free instruction, Go defines shifts by >= 64 as 0, and
// the zero-mantissa case is folded in with a mask instead of a
// comparison. This is several times faster than the masked ladder, and
// fprNorm64 sits inside fprAdd, the hottest operation of the FFT.
//
// On other architectures bits.LeadingZeros64 may fall back to a pure
// Go implementation with value-dependent branches and a secret-indexed
// table lookup, so they use fprNorm64Ladder instead (see
// fpr_norm64_portable.go). TestFprNorm64Equivalence checks the two
// forms agree.
//
//go:nosplit
func fprNorm64(m uint64, e int) (uint64, int) {
	e -= 63
	nz := int(uint64(m|-m) >> 63) // 1 if m != 0, else 0
	lz := bits.LeadingZeros64(m)  // 64 when m == 0
	m <<= uint(lz) & 63
	e += (63 - lz) & -nz
	return m, e
}
