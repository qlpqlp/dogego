package falcon

import (
	sha3 "golang.org/x/crypto/sha3"
)

const q = 12289

// hashToPoint hashes SHAKE256(salt || msg) to n = 2^logn polynomial
// coefficients in [0, q-1]. Unlike FN-DSA, Falcon extracts 16-bit
// values in big-endian order and hashes the message directly (no
// 64-byte intermediate representative). Matches
// falcon_inner_hash_to_point_vartime.
func hashToPoint(logn uint, saltVersion byte, msg []byte, c []uint16) {
	salt := writeSalt(logn, saltVersion)
	hashToPointBytes(logn, salt[:], msg, c)
}

// hashToPointBytes hashes SHAKE256(prefix || msg) to n coefficients.
// Deterministic Falcon passes a fixed 40-byte salt. Classic Falcon-512
// passes the 40-byte signature nonce. The extraction matches
// falcon_inner_hash_to_point_vartime.
func hashToPointBytes(logn uint, prefix, msg []byte, c []uint16) {
	sh := sha3.NewShake256()
	sh.Write(prefix)
	sh.Write(msg)
	n := 1 << logn
	i := 0
	var b [2]byte
	for i < n {
		sh.Read(b[:])
		w := uint32(b[0])<<8 | uint32(b[1])
		if w < 61445 {
			for w >= q {
				w -= q
			}
			c[i] = uint16(w)
			i++
		}
	}
}
