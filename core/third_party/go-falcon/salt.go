package falcon

// writeSalt builds the fixed 40-byte salt used by deterministic Falcon
// in place of the random nonce: version byte, logn byte, then the
// domain separator "FALCON_DET" zero-padded to 38 bytes. This matches
// falcon_det1024_write_salt / falcon_det512_write_salt in the C
// reference.
func writeSalt(logn uint, saltVersion byte) [40]byte {
	var salt [40]byte
	salt[0] = saltVersion
	salt[1] = byte(logn)
	copy(salt[2:], "FALCON_DET")
	return salt
}
