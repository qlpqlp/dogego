package falcon

import "runtime"

// Best-effort zeroization of secret-bearing memory. Go gives no
// compiler or runtime guarantee that cleared memory has no other
// copies (stack growth copies stacks, values spill to registers, the
// OS may swap), so this shrinks the window during which secrets sit in
// reachable memory; it cannot make erasure absolute. See the security
// notes in the README for the exact scope.

// wipe zeroes a slice of scalar values. The runtime.KeepAlive makes
// the slice reachable until after the clear, so the stores cannot be
// discarded as dead ahead of a collection.
func wipe[T ~byte | ~int8 | ~int16 | ~uint16 | ~int32 | ~uint32 | ~uint64](v []T) {
	clear(v)
	runtime.KeepAlive(v)
}

// ntruScratch tracks every temporary slice allocated by the NTRU
// solver so that solveNTRU can wipe them all at a single point, on
// success and on every failure path alike. Allocation stays per-site
// (the solver's aliasing is untouched); only the wiping responsibility
// is consolidated.
type ntruScratch struct {
	u32 [][]uint32
	f64 [][]fpr
	i32 [][]int32
}

func (ws *ntruScratch) mkU32(n int) []uint32 {
	s := make([]uint32, n)
	ws.u32 = append(ws.u32, s)
	return s
}

func (ws *ntruScratch) mkFpr(n int) []fpr {
	s := make([]fpr, n)
	ws.f64 = append(ws.f64, s)
	return s
}

func (ws *ntruScratch) mkI32(n int) []int32 {
	s := make([]int32, n)
	ws.i32 = append(ws.i32, s)
	return s
}

func (ws *ntruScratch) wipe() {
	for _, s := range ws.u32 {
		wipe(s)
	}
	for _, s := range ws.f64 {
		wipe(s)
	}
	for _, s := range ws.i32 {
		wipe(s)
	}
}
