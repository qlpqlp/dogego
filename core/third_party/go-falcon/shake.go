package falcon

import (
	sha3 "golang.org/x/crypto/sha3"
)

// newShake returns a SHAKE256 instance in output mode over the given
// input, the construction used both to seed the deterministic signing
// PRNG (SHAKE256(logn || privkey || msg)) and by the KAT generator.
// The concrete ShakeHash type is returned (not just io.Reader) so
// callers can Reset it, which zeroes the permutation state absorbed
// from secret input. This module requires golang.org/x/crypto >=
// v0.25.0, whose generic sponge absorbs input and squeezes output
// directly in the permutation state: Reset therefore also clears
// buffered input and pending output. Older versions kept a separate
// storage buffer that Reset truncated without wiping, leaving
// secret-derived bytes behind. Known exception: on s390x with the
// SHA-3 facility, NewShake256 selects an assembly-backed state whose
// Reset still leaves its separate storage buffer unwiped, so the
// wiping guarantee does not hold there.
func newShake(input ...[]byte) sha3.ShakeHash {
	sh := sha3.NewShake256()
	for _, b := range input {
		sh.Write(b)
	}
	return sh
}

// fprSigmaMin returns the sigma_min lower bound for a given degree, as
// IEEE-754 binary64 bits (the fpr_sigma_min table of fpr.h).
func fprSigmaMin(logn uint) uint64 {
	table := [11]uint64{
		0, // unused
		4607707126469777035,
		4607777455861499430,
		4607846828256951418,
		4607949175006100261,
		4608049571757433526,
		4608148125896792003,
		4608244935301382692,
		4608340089478362016,
		4608433670533905013,
		4608525754002622308,
	}
	return table[logn]
}
