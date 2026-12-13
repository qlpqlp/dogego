package falcon

import "runtime"

// Size helper functions mirroring the FALCON_*_SIZE macros of falcon.h,
// combined with the deterministic-mode adjustment (40-byte salt
// replaced by a 1-byte salt version).
func privateKeySize(logn uint) int {
	return int((10-(logn>>1))<<(logn-2)) + (1 << logn) + 1
}
func publicKeySize(logn uint) int {
	return 7<<(logn-2) + 1
}
func ctSignatureSize(logn uint) int {
	return (3 << (logn - 1)) + 41 - 40 + 1
}
func signatureMaxSize(logn uint) int {
	return ((((11 << logn) + (101 >> (10 - logn))) + 7) >> 3) + 41 - 40 + 1
}

const (
	logn1024 = 10
	logn512  = 9

	// Det1024N is the degree of Falcon-Det1024 polynomials.
	Det1024N = 1 << logn1024
	// Det1024PublicKeySize is the size of a Falcon-Det1024 public key.
	Det1024PublicKeySize = 7<<(logn1024-2) + 1
	// Det1024PrivateKeySize is the size of a Falcon-Det1024 private key.
	Det1024PrivateKeySize = ((10 - (logn1024 >> 1)) << (logn1024 - 2)) + (1 << logn1024) + 1
	// Det1024CTSignatureSize is the size of a det1024 signature in CT format.
	Det1024CTSignatureSize = (3 << (logn1024 - 1)) + 2
	// Det1024SignatureMaxSize is the maximum size of a det1024 compressed signature.
	Det1024SignatureMaxSize = ((((11 << logn1024) + (101 >> (10 - logn1024))) + 7) >> 3) + 2
	// Det1024CurrentSaltVersion is the salt version used to compute det1024 signatures.
	Det1024CurrentSaltVersion = 0

	// Det512N is the degree of Falcon-Det512 polynomials.
	Det512N = 1 << logn512
	// Det512PublicKeySize is the size of a Falcon-Det512 public key.
	Det512PublicKeySize = 7<<(logn512-2) + 1
	// Det512PrivateKeySize is the size of a Falcon-Det512 private key.
	Det512PrivateKeySize = ((10 - (logn512 >> 1)) << (logn512 - 2)) + (1 << logn512) + 1
	// Det512CTSignatureSize is the size of a det512 signature in CT format.
	Det512CTSignatureSize = (3 << (logn512 - 1)) + 2
	// Det512SignatureMaxSize is the maximum size of a det512 compressed signature.
	Det512SignatureMaxSize = ((((11 << logn512) + (101 >> (10 - logn512))) + 7) >> 3) + 2
	// Det512CurrentSaltVersion is the salt version used to compute det512 signatures.
	Det512CurrentSaltVersion = 0
)

// Unprefixed aliases for the det1024 constants, kept for drop-in
// compatibility with github.com/algorand/falcon, where det1024 was the
// original unprefixed API and det512 was added later with a prefix.
// New code should prefer the Det1024-prefixed names.
const (
	// N is the degree of Falcon-Det1024 polynomials.
	N = Det1024N
	// PublicKeySize is the size of a Falcon-Det1024 public key.
	PublicKeySize = Det1024PublicKeySize
	// PrivateKeySize is the size of a Falcon-Det1024 private key.
	PrivateKeySize = Det1024PrivateKeySize
	// CTSignatureSize is the size of a det1024 signature in CT format.
	CTSignatureSize = Det1024CTSignatureSize
	// SignatureMaxSize is the maximum size of a det1024 compressed signature.
	SignatureMaxSize = Det1024SignatureMaxSize
	// CurrentSaltVersion is the salt version used to compute det1024 signatures.
	CurrentSaltVersion = Det1024CurrentSaltVersion
)

// Signature header bytes: the ordinary Falcon compressed (0x30+logn)
// and CT (0x50+logn) headers with the MSB set to mark deterministic
// mode.
const (
	sigCompressedHeader1024 = (0x30 + logn1024) | 0x80
	sigCTHeader1024         = (0x50 + logn1024) | 0x80
	sigCompressedHeader512  = (0x30 + logn512) | 0x80
	sigCTHeader512          = (0x50 + logn512) | 0x80
)

// Det1024PublicKey is a Falcon-Det1024 public key.
type Det1024PublicKey [Det1024PublicKeySize]byte

// Det1024PrivateKey is a Falcon-Det1024 private key.
type Det1024PrivateKey [Det1024PrivateKeySize]byte

// Det1024CompressedSignature is a det1024 signature in variable-length
// compressed form.
type Det1024CompressedSignature []byte

// Det1024CTSignature is a det1024 signature in fixed-length
// constant-time form.
type Det1024CTSignature [Det1024CTSignatureSize]byte

// Unprefixed aliases for the det1024 types (see the constant aliases
// above for the compatibility rationale). Aliases denote the identical
// type: values, methods and conversions are interchangeable between
// the two names.
type (
	// PublicKey is a Falcon-Det1024 public key.
	PublicKey = Det1024PublicKey
	// PrivateKey is a Falcon-Det1024 private key.
	PrivateKey = Det1024PrivateKey
	// CompressedSignature is a det1024 signature in variable-length
	// compressed form.
	CompressedSignature = Det1024CompressedSignature
	// CTSignature is a det1024 signature in fixed-length
	// constant-time form.
	CTSignature = Det1024CTSignature
)

// Det1024GenerateKey generates a det1024 key pair deterministically
// from SHAKE256(seed), matching falcon_det1024_keygen seeded with
// shake256_init_prng_from_seed.
func Det1024GenerateKey(seed []byte) (Det1024PublicKey, Det1024PrivateKey, error) {
	var pk Det1024PublicKey
	var sk Det1024PrivateKey
	pub, priv, err := generateKeyInner(logn1024, seed)
	if err != nil {
		return pk, sk, err
	}
	copy(pk[:], pub)
	copy(sk[:], priv)
	wipe(priv)
	return pk, sk, nil
}

// GenerateKey is Det1024GenerateKey under its historical unprefixed
// name.
func GenerateKey(seed []byte) (Det1024PublicKey, Det1024PrivateKey, error) {
	return Det1024GenerateKey(seed)
}

// SignCompressed deterministically signs msg, matching
// falcon_det1024_sign_compressed byte for byte.
func (sk *Det1024PrivateKey) SignCompressed(msg []byte) (Det1024CompressedSignature, error) {
	sig, err := signCompressedInner(logn1024, Det1024CurrentSaltVersion, sk[:], msg)
	return Det1024CompressedSignature(sig), err
}

// ConvertToCT converts a compressed det1024 signature to CT form.
// The pointer receiver carries no semantics (the signature is not
// modified); it mirrors the cgo wrapper's method shape exactly.
func (sig *Det1024CompressedSignature) ConvertToCT() (Det1024CTSignature, error) {
	var ct Det1024CTSignature
	out, err := convertToCTInner(logn1024, *sig)
	if err != nil {
		return ct, err
	}
	copy(ct[:], out)
	return ct, nil
}

// Verify checks a compressed det1024 signature.
func (pk *Det1024PublicKey) Verify(sig Det1024CompressedSignature, msg []byte) error {
	if len(sig) < 1 || sig[0] != sigCompressedHeader1024 {
		return ErrVerifyFail
	}
	return verifyInner(logn1024, pk[:], sig, false, msg)
}

// VerifyCTSignature checks a CT-format det1024 signature.
func (pk *Det1024PublicKey) VerifyCTSignature(sig Det1024CTSignature, msg []byte) error {
	if sig[0] != sigCTHeader1024 {
		return ErrVerifyFail
	}
	return verifyInner(logn1024, pk[:], sig[:], true, msg)
}

// SaltVersion returns the salt version byte of a compressed signature.
// Like the cgo wrapper, it returns 0 for a signature too short to
// carry one (such a signature is malformed and never verifies).
func (sig Det1024CompressedSignature) SaltVersion() byte {
	if len(sig) < 2 {
		return 0
	}
	return sig[1]
}

// SaltVersion returns the salt version byte of a CT signature.
func (sig *Det1024CTSignature) SaltVersion() byte {
	return sig[1]
}

// Zeroize clears this particular Det1024PrivateKey value. Because
// Det1024PrivateKey is an array, ordinary assignment copies it:
//
//	copyOfKey := key
//	key.Zeroize() // copyOfKey still contains the key
//
// Zeroize cannot erase copies previously made into interfaces, other
// variables, serialized buffers, logs, or application-owned storage,
// and Go gives no general guarantee that stale copies (e.g. from stack
// growth) do not persist elsewhere in memory.
func (sk *Det1024PrivateKey) Zeroize() {
	if sk != nil {
		clear(sk[:])
		runtime.KeepAlive(sk)
	}
}

// Coefficients unpacks a public key representing a ring element h to
// its vector of polynomial coefficients, i.e.,
//
//	h(x) = h[0] + h[1] * x + h[2] * x^2 + ... + h[1023] * x^1023.
//
// Returns an error if the public key is invalid.
func (pk *Det1024PublicKey) Coefficients() (h [Det1024N]uint16, err error) {
	err = pubkeyCoeffsInner(h[:], logn1024, pk[:])
	return
}

// S2Coefficients unpacks a signature in CT format to the vector of
// polynomial coefficients of the associated ring element s_2. See
// Section 3.10 of the Falcon specification for details. Returns an
// error if sig cannot be properly unpacked.
func (sig *Det1024CTSignature) S2Coefficients() (s2 [Det1024N]int16, err error) {
	err = s2CoeffsInner(s2[:], logn1024, sig[:])
	return
}

// Det1024S1Coefficients computes the vector of polynomial coefficients
// of s_1 = c - s_2 * h, given the unpacked values h, c, and s_2. See
// Section 3.10 of the Falcon specification for details. Returns an
// error if the aggregate (s_1,s_2) vector is not short enough to
// constitute a valid signature (for the public key corresponding to h,
// the hash digest corresponding to c, and the signature corresponding
// to s_2).
func Det1024S1Coefficients(h [Det1024N]uint16, c [Det1024N]uint16, s2 [Det1024N]int16) (s1 [Det1024N]int16, err error) {
	err = s1CoeffsInner(s1[:], h[:], c[:], s2[:], logn1024)
	return
}

// S1Coefficients is Det1024S1Coefficients under its historical
// unprefixed name.
func S1Coefficients(h [Det1024N]uint16, c [Det1024N]uint16, s2 [Det1024N]int16) ([Det1024N]int16, error) {
	return Det1024S1Coefficients(h, c, s2)
}

// Det1024HashToPointCoefficients hashes msg using the fixed 40-byte
// salt specified by saltVersion, to a ring element c, represented by
// its vector of polynomial coefficients. See Section 3.7 of the Falcon
// specification for the details of the hashing, and Section 2.3.2-3 of
// the Deterministic Falcon specification for the definition of the
// fixed salt.
func Det1024HashToPointCoefficients(msg []byte, saltVersion byte) (c [Det1024N]uint16) {
	hashToPoint(logn1024, saltVersion, msg, c[:])
	return
}

// HashToPointCoefficients is Det1024HashToPointCoefficients under its
// historical unprefixed name.
func HashToPointCoefficients(msg []byte, saltVersion byte) [Det1024N]uint16 {
	return Det1024HashToPointCoefficients(msg, saltVersion)
}

// Det512PublicKey is a Falcon-Det512 public key.
type Det512PublicKey [Det512PublicKeySize]byte

// Det512PrivateKey is a Falcon-Det512 private key.
type Det512PrivateKey [Det512PrivateKeySize]byte

// Det512CompressedSignature is a det512 signature in variable-length
// compressed form.
type Det512CompressedSignature []byte

// Det512CTSignature is a det512 signature in fixed-length
// constant-time form.
type Det512CTSignature [Det512CTSignatureSize]byte

// Det512GenerateKey generates a det512 key pair deterministically from
// SHAKE256(seed), matching falcon_det512_keygen.
func Det512GenerateKey(seed []byte) (Det512PublicKey, Det512PrivateKey, error) {
	var pk Det512PublicKey
	var sk Det512PrivateKey
	pub, priv, err := generateKeyInner(logn512, seed)
	if err != nil {
		return pk, sk, err
	}
	copy(pk[:], pub)
	copy(sk[:], priv)
	wipe(priv)
	return pk, sk, nil
}

// SignCompressed deterministically signs msg, matching
// falcon_det512_sign_compressed byte for byte.
func (sk *Det512PrivateKey) SignCompressed(msg []byte) (Det512CompressedSignature, error) {
	sig, err := signCompressedInner(logn512, Det512CurrentSaltVersion, sk[:], msg)
	return Det512CompressedSignature(sig), err
}

// ConvertToCT converts a compressed det512 signature to CT form.
// The pointer receiver carries no semantics (the signature is not
// modified); it mirrors the cgo wrapper's method shape exactly.
func (sig *Det512CompressedSignature) ConvertToCT() (Det512CTSignature, error) {
	var ct Det512CTSignature
	out, err := convertToCTInner(logn512, *sig)
	if err != nil {
		return ct, err
	}
	copy(ct[:], out)
	return ct, nil
}

// Verify checks a compressed det512 signature.
func (pk *Det512PublicKey) Verify(sig Det512CompressedSignature, msg []byte) error {
	if len(sig) < 1 || sig[0] != sigCompressedHeader512 {
		return ErrVerifyFail
	}
	return verifyInner(logn512, pk[:], sig, false, msg)
}

// VerifyCTSignature checks a CT-format det512 signature.
func (pk *Det512PublicKey) VerifyCTSignature(sig Det512CTSignature, msg []byte) error {
	if sig[0] != sigCTHeader512 {
		return ErrVerifyFail
	}
	return verifyInner(logn512, pk[:], sig[:], true, msg)
}

// SaltVersion returns the salt version byte of a compressed signature.
// Like the cgo wrapper, it returns 0 for a signature too short to
// carry one.
func (sig Det512CompressedSignature) SaltVersion() byte {
	if len(sig) < 2 {
		return 0
	}
	return sig[1]
}

// SaltVersion returns the salt version byte of a CT signature.
func (sig *Det512CTSignature) SaltVersion() byte {
	return sig[1]
}

// Zeroize clears this particular Det512PrivateKey value; see
// Det1024PrivateKey.Zeroize for what it can and cannot erase.
func (sk *Det512PrivateKey) Zeroize() {
	if sk != nil {
		clear(sk[:])
		runtime.KeepAlive(sk)
	}
}

// Coefficients unpacks a public key representing a ring element h to
// its vector of polynomial coefficients, i.e.,
//
//	h(x) = h[0] + h[1] * x + h[2] * x^2 + ... + h[511] * x^511.
//
// Returns an error if the public key is invalid.
func (pk *Det512PublicKey) Coefficients() (h [Det512N]uint16, err error) {
	err = pubkeyCoeffsInner(h[:], logn512, pk[:])
	return
}

// S2Coefficients unpacks a signature in CT format to the vector of
// polynomial coefficients of the associated ring element s_2. See
// Section 3.10 of the Falcon specification for details. Returns an
// error if sig cannot be properly unpacked.
func (sig *Det512CTSignature) S2Coefficients() (s2 [Det512N]int16, err error) {
	err = s2CoeffsInner(s2[:], logn512, sig[:])
	return
}

// Det512S1Coefficients computes the vector of polynomial coefficients
// of s_1 = c - s_2 * h, given the unpacked values h, c, and s_2. See
// Section 3.10 of the Falcon specification for details. Returns an
// error if the aggregate (s_1,s_2) vector is not short enough to
// constitute a valid signature (for the public key corresponding to h,
// the hash digest corresponding to c, and the signature corresponding
// to s_2).
func Det512S1Coefficients(h [Det512N]uint16, c [Det512N]uint16, s2 [Det512N]int16) (s1 [Det512N]int16, err error) {
	err = s1CoeffsInner(s1[:], h[:], c[:], s2[:], logn512)
	return
}

// Det512HashToPointCoefficients hashes msg using the fixed 40-byte
// salt specified by saltVersion, to a ring element c, represented by
// its vector of polynomial coefficients. See Section 3.7 of the Falcon
// specification for the details of the hashing, and Section 2.3.2-3 of
// the Deterministic Falcon specification for the definition of the
// fixed salt.
func Det512HashToPointCoefficients(msg []byte, saltVersion byte) (c [Det512N]uint16) {
	hashToPoint(logn512, saltVersion, msg, c[:])
	return
}
