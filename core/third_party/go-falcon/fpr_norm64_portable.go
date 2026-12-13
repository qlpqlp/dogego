//go:build !amd64 && !arm64

package falcon

// fprNorm64 on architectures without a verified branch-free
// count-leading-zeros lowering is the C reference's masked ladder,
// whose constant-count 64-bit operations decompose into branch-free
// 32-bit code on 32-bit targets. See fpr_norm64_clz.go for the fast
// form used on the machine-verified architectures.
//
//go:nosplit
func fprNorm64(m uint64, e int) (uint64, int) {
	return fprNorm64Ladder(m, e)
}
